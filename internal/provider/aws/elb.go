package aws

import (
	"context"
	"strconv"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	elb "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// fetchLoadBalancers lists ALBs/NLBs/GWLBs and their target groups, and
// asks each target group which targets it routes to and whether they are
// healthy.
func fetchLoadBalancers(ctx context.Context, s scope) ([]model.Resource, error) {
	client := elb.NewFromConfig(s.cfg)
	var resources []model.Resource

	lbs := elb.NewDescribeLoadBalancersPaginator(client, &elb.DescribeLoadBalancersInput{})
	for lbs.HasMorePages() {
		page, err := lbs.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, lb := range page.LoadBalancers {
			resources = append(resources, loadBalancerToResource(s, lb))
		}
	}

	var groups []types.TargetGroup
	tgs := elb.NewDescribeTargetGroupsPaginator(client, &elb.DescribeTargetGroupsInput{})
	for tgs.HasMorePages() {
		page, err := tgs.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		groups = append(groups, page.TargetGroups...)
	}

	tgResources := make([]model.Resource, len(groups))
	type item struct {
		i int
		g types.TargetGroup
	}
	items := make([]item, len(groups))
	for i, g := range groups {
		items[i] = item{i, g}
	}
	forEach(items, 6, func(it item) {
		r := targetGroupToResource(s, it.g)
		health, err := client.DescribeTargetHealth(ctx, &elb.DescribeTargetHealthInput{TargetGroupArn: it.g.TargetGroupArn})
		if err == nil {
			applyTargetHealth(s, &r, it.g.TargetType, health.TargetHealthDescriptions)
		}
		tgResources[it.i] = r
	})
	return append(resources, tgResources...), nil
}

func loadBalancerToResource(s scope, lb types.LoadBalancer) model.Resource {
	arn := awssdk.ToString(lb.LoadBalancerArn)
	r := s.resource(model.CategoryNetwork, "load-balancer", lastSegment(arn), awssdk.ToString(lb.LoadBalancerName))
	r.ARN = arn
	r.Health = model.HealthUnknown
	if lb.State != nil {
		r.Status = string(lb.State.Code)
		switch lb.State.Code {
		case types.LoadBalancerStateEnumActive:
			r.Health = model.HealthOK
		case types.LoadBalancerStateEnumProvisioning, types.LoadBalancerStateEnumActiveImpaired:
			r.Health = model.HealthWarn
		case types.LoadBalancerStateEnumFailed:
			r.Health = model.HealthDown
		}
	}
	if lb.Scheme == types.LoadBalancerSchemeEnumInternetFacing {
		r.Exposure = "internet-facing " + string(lb.Type) + " load balancer"
	}
	dns := awssdk.ToString(lb.DNSName)
	if dns != "" {
		r.Aliases = []string{dns}
	}
	r.Details = []model.Detail{
		{Label: "Type", Value: string(lb.Type)},
		{Label: "Scheme", Value: string(lb.Scheme)},
		{Label: "DNS Name", Value: dns},
		{Label: "IP Type", Value: string(lb.IpAddressType)},
		{Label: "Created", Value: formatTime(lb.CreatedTime)},
	}
	relTo(&r.Relations, model.RelInNetwork, vpcARN(s, awssdk.ToString(lb.VpcId)), "")
	for _, sg := range lb.SecurityGroups {
		relTo(&r.Relations, model.RelSecuredBy, sgARN(s, sg), "")
	}
	return r
}

func targetGroupToResource(s scope, g types.TargetGroup) model.Resource {
	arn := awssdk.ToString(g.TargetGroupArn)
	r := s.resource(model.CategoryNetwork, "target-group", lastSegment(arn), awssdk.ToString(g.TargetGroupName))
	r.ARN = arn
	r.Status = "no load balancer"
	r.Health = model.HealthWarn
	if len(g.LoadBalancerArns) > 0 {
		r.Status, r.Health = "attached", model.HealthOK
	}

	port := ""
	if g.Port != nil {
		port = strconv.Itoa(int(*g.Port))
	}
	r.Details = []model.Detail{
		{Label: "Target Type", Value: string(g.TargetType)},
		{Label: "Protocol", Value: string(g.Protocol)},
		{Label: "Port", Value: port},
		{Label: "Health Check", Value: string(g.HealthCheckProtocol) + " " + awssdk.ToString(g.HealthCheckPath)},
	}
	for _, lb := range g.LoadBalancerArns {
		relFrom(&r.Relations, model.RelRoutesTo, lb, "")
	}
	relTo(&r.Relations, model.RelInNetwork, vpcARN(s, awssdk.ToString(g.VpcId)), "")
	return r
}

// applyTargetHealth links the group to each registered target and sums
// up their health into the group's status.
func applyTargetHealth(s scope, r *model.Resource, targetType types.TargetTypeEnum, ths []types.TargetHealthDescription) {
	healthy, unhealthy := 0, 0
	for _, th := range ths {
		if th.Target == nil {
			continue
		}
		id := awssdk.ToString(th.Target.Id)
		target := id
		if targetType == types.TargetTypeEnumInstance {
			target = instanceARN(s, id)
		}
		via := ""
		if th.Target.Port != nil {
			via = "port " + strconv.Itoa(int(*th.Target.Port))
		}
		state := types.TargetHealthStateEnumUnavailable
		if th.TargetHealth != nil {
			state = th.TargetHealth.State
		}
		switch state {
		case types.TargetHealthStateEnumHealthy:
			healthy++
		case types.TargetHealthStateEnumUnused, types.TargetHealthStateEnumDraining, types.TargetHealthStateEnumInitial:
		default:
			unhealthy++
			if via != "" {
				via += ", "
			}
			via += string(state)
		}
		relTo(&r.Relations, model.RelRoutesTo, target, via)
	}

	total := healthy + unhealthy
	r.Details = append(r.Details,
		model.Detail{Label: "Healthy Targets", Value: strconv.Itoa(healthy) + "/" + strconv.Itoa(total)})
	switch {
	case r.Status == "no load balancer":
	case total == 0:
		r.Status, r.Health = "no targets", model.HealthWarn
	case healthy == 0:
		r.Status, r.Health = "all unhealthy", model.HealthDown
	case unhealthy > 0:
		r.Status, r.Health = strconv.Itoa(unhealthy)+" unhealthy", model.HealthWarn
	default:
		r.Status, r.Health = "healthy", model.HealthOK
	}
}
