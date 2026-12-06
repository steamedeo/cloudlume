package aws

import (
	"context"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// fetchStorage lists S3 buckets, which is a global (partition-wide) API
// call rather than per-region. Each bucket's own region is looked up, and
// its event notifications read from that region.
func fetchStorage(ctx context.Context, s scope) ([]model.Resource, error) {
	client := s3.NewFromConfig(s.cfg)

	out, err := client.ListBuckets(ctx, &s3.ListBucketsInput{})
	if err != nil {
		return nil, err
	}

	resources := make([]model.Resource, len(out.Buckets))
	type item struct {
		i int
		b types.Bucket
	}
	items := make([]item, len(out.Buckets))
	for i, b := range out.Buckets {
		items[i] = item{i, b}
	}
	forEach(items, 8, func(it item) {
		resources[it.i] = bucketToResource(ctx, s, client, it.b)
	})
	return resources, nil
}

func bucketToResource(ctx context.Context, s scope, client *s3.Client, b types.Bucket) model.Resource {
	name := awssdk.ToString(b.Name)

	region := "us-east-1"
	if loc, err := client.GetBucketLocation(ctx, &s3.GetBucketLocationInput{Bucket: b.Name}); err == nil {
		if r := string(loc.LocationConstraint); r != "" {
			region = r
		}
	}

	r := s.resource(model.CategoryStorage, "s3-bucket", name, "")
	r.Region = region
	r.ARN = s.arn("s3", "", name)
	r.Status = "available"
	r.Health = model.HealthOK
	r.Details = []model.Detail{
		{Label: "Created", Value: formatTime(b.CreationDate)},
	}
	// The host names CloudFront origins and DNS records use for a bucket.
	r.Aliases = []string{
		name + ".s3.amazonaws.com",
		name + ".s3." + region + ".amazonaws.com",
		name + ".s3-" + region + ".amazonaws.com",
		name + ".s3-website-" + region + ".amazonaws.com",
		name + ".s3-website." + region + ".amazonaws.com",
	}

	// Notification config and policy status must be read from the
	// bucket's own region.
	regional := s3.NewFromConfig(s.cfg, func(o *s3.Options) { o.Region = region })
	// No policy (NoSuchBucketPolicy) or no permission both mean "not
	// known to be public".
	if ps, err := regional.GetBucketPolicyStatus(ctx, &s3.GetBucketPolicyStatusInput{Bucket: b.Name}); err == nil &&
		ps.PolicyStatus != nil && awssdk.ToBool(ps.PolicyStatus.IsPublic) {
		r.Exposure = "public bucket policy"
	}
	n, err := regional.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: b.Name})
	if err == nil {
		for _, c := range n.LambdaFunctionConfigurations {
			relTo(&r.Relations, model.RelNotifies, awssdk.ToString(c.LambdaFunctionArn), eventsVia(c.Events))
		}
		for _, c := range n.QueueConfigurations {
			relTo(&r.Relations, model.RelNotifies, awssdk.ToString(c.QueueArn), eventsVia(c.Events))
		}
		for _, c := range n.TopicConfigurations {
			relTo(&r.Relations, model.RelNotifies, awssdk.ToString(c.TopicArn), eventsVia(c.Events))
		}
		if n.EventBridgeConfiguration != nil {
			relTo(&r.Relations, model.RelNotifies, s.arn("events", region, "event-bus/default"), "EventBridge")
		}
	}
	return r
}

func eventsVia(events []types.Event) string {
	if len(events) == 0 {
		return ""
	}
	via := string(events[0])
	if len(events) > 1 {
		via += " +more"
	}
	return via
}
