package aws

import (
	"context"
	"strconv"
	"strings"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// fetchRoute53 lists hosted zones and the records in them that point
// somewhere: aliases, CNAMEs and A/AAAA records. Those are where traffic
// enters an application, so each becomes a resource linked to its target.
func fetchRoute53(ctx context.Context, s scope) ([]model.Resource, error) {
	client := route53.NewFromConfig(s.cfg)

	var zones []types.HostedZone
	p := route53.NewListHostedZonesPaginator(client, &route53.ListHostedZonesInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		zones = append(zones, page.HostedZones...)
	}

	var resources []model.Resource
	for _, z := range zones {
		zoneID := strings.TrimPrefix(awssdk.ToString(z.Id), "/hostedzone/")
		zoneName := strings.TrimSuffix(awssdk.ToString(z.Name), ".")
		zr := s.resource(model.CategoryNetwork, "route53-zone", zoneID, zoneName)
		// Route 53 ARNs carry no account id.
		zr.ARN = "arn:" + s.partition + ":route53:::hostedzone/" + zoneID
		zr.Status = "available"
		zr.Health = model.HealthOK
		visibility := "public"
		if z.Config != nil && z.Config.PrivateZone {
			visibility = "private"
		}
		zr.Details = []model.Detail{
			{Label: "Visibility", Value: visibility},
			{Label: "Record Count", Value: strconv.FormatInt(awssdk.ToInt64(z.ResourceRecordSetCount), 10)},
			{Label: "Comment", Value: commentOf(z)},
		}

		records, err := zoneRecords(ctx, s, client, z.Id, zoneID, zoneName, visibility == "public")
		resources = append(resources, zr)
		resources = append(resources, records...)
		if err != nil {
			return resources, err
		}
	}
	return resources, nil
}

func commentOf(z types.HostedZone) string {
	if z.Config == nil {
		return ""
	}
	return awssdk.ToString(z.Config.Comment)
}

func zoneRecords(ctx context.Context, s scope, client *route53.Client, zoneRef *string, zoneID, zoneName string, public bool) ([]model.Resource, error) {
	var resources []model.Resource
	p := route53.NewListResourceRecordSetsPaginator(client, &route53.ListResourceRecordSetsInput{HostedZoneId: zoneRef})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, rs := range page.ResourceRecordSets {
			if r, ok := recordToResource(s, rs, zoneID, zoneName); ok {
				if public {
					r.Exposure = "public DNS name"
				}
				resources = append(resources, r)
			}
		}
	}
	return resources, nil
}

func recordToResource(s scope, rs types.ResourceRecordSet, zoneID, zoneName string) (model.Resource, bool) {
	switch rs.Type {
	case types.RRTypeA, types.RRTypeAaaa, types.RRTypeCname:
	default:
		return model.Resource{}, false
	}
	name := strings.TrimSuffix(awssdk.ToString(rs.Name), ".")
	id := zoneID + "/" + name + "/" + string(rs.Type)
	if set := awssdk.ToString(rs.SetIdentifier); set != "" {
		id += "/" + set
	}
	r := s.resource(model.CategoryNetwork, "dns-record", id, name)
	r.Status = string(rs.Type)
	r.Health = model.HealthOK
	r.Aliases = []string{name}

	var values []string
	if rs.AliasTarget != nil {
		target := strings.TrimSuffix(awssdk.ToString(rs.AliasTarget.DNSName), ".")
		values = append(values, target)
		r.Status += " alias"
		relTo(&r.Relations, model.RelRoutesTo, target, "alias")
	}
	for _, v := range rs.ResourceRecords {
		val := strings.TrimSuffix(awssdk.ToString(v.Value), ".")
		values = append(values, val)
		relTo(&r.Relations, model.RelRoutesTo, val, string(rs.Type))
	}

	routing := "simple"
	switch {
	case rs.Weight != nil:
		routing = "weighted " + strconv.FormatInt(*rs.Weight, 10)
	case rs.Failover != "":
		routing = "failover " + string(rs.Failover)
	case rs.Region != "":
		routing = "latency " + string(rs.Region)
	case rs.GeoLocation != nil:
		routing = "geolocation"
	}
	r.Details = []model.Detail{
		{Label: "Zone", Value: zoneName},
		{Label: "Type", Value: string(rs.Type)},
		{Label: "Values", Value: strings.Join(values, ", ")},
		{Label: "Routing", Value: routing},
		{Label: "Health Check", Value: awssdk.ToString(rs.HealthCheckId)},
	}
	if rs.TTL != nil {
		r.Details = append(r.Details, model.Detail{Label: "TTL", Value: strconv.FormatInt(*rs.TTL, 10) + "s"})
	}
	return r, true
}
