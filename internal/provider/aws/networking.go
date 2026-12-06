package aws

import (
	"context"
	"strings"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// fetchNetworking lists CloudFront distributions, which — like S3 — is a
// global (partition-wide) API rather than per-region.
func fetchNetworking(ctx context.Context, s scope) ([]model.Resource, error) {
	client := cloudfront.NewFromConfig(s.cfg)

	var resources []model.Resource
	paginator := cloudfront.NewListDistributionsPaginator(client, &cloudfront.ListDistributionsInput{})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		if page.DistributionList == nil {
			continue
		}
		for _, d := range page.DistributionList.Items {
			resources = append(resources, distributionToResource(s, d))
		}
	}
	return resources, nil
}

func distributionToResource(s scope, d types.DistributionSummary) model.Resource {
	id := awssdk.ToString(d.Id)

	name := awssdk.ToString(d.DomainName)
	var aliases []string
	if d.Aliases != nil && len(d.Aliases.Items) > 0 {
		aliases = d.Aliases.Items
		name = strings.Join(aliases, ", ")
	}

	r := s.resource(model.CategoryNetwork, "cloudfront-distribution", id, name)
	r.ARN = awssdk.ToString(d.ARN)
	r.Status = awssdk.ToString(d.Status)
	r.Health = model.HealthUnknown
	enabled := awssdk.ToBool(d.Enabled)
	switch {
	case !enabled:
		r.Health = model.HealthWarn
	case r.Status == "Deployed":
		r.Health = model.HealthOK
	case r.Status == "InProgress":
		r.Health = model.HealthWarn
	}

	if enabled {
		r.Exposure = "CDN distribution"
	}
	// DNS records point at the distribution by its domain or a CNAME.
	r.Aliases = append([]string{awssdk.ToString(d.DomainName)}, aliases...)

	r.Details = []model.Detail{
		{Label: "Domain", Value: awssdk.ToString(d.DomainName)},
		{Label: "Enabled", Value: yesNo(enabled)},
		{Label: "Price Class", Value: string(d.PriceClass)},
		{Label: "HTTP Version", Value: string(d.HttpVersion)},
		{Label: "WAF", Value: lastSegment(awssdk.ToString(d.WebACLId))},
		{Label: "Comment", Value: awssdk.ToString(d.Comment)},
		{Label: "Last Modified", Value: formatTime(d.LastModifiedTime)},
	}

	if d.Origins != nil {
		for _, o := range d.Origins.Items {
			relTo(&r.Relations, model.RelRoutesTo, awssdk.ToString(o.DomainName), "origin "+awssdk.ToString(o.Id))
		}
	}
	return r
}
