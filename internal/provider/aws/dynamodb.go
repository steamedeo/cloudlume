package aws

import (
	"context"
	"strconv"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

func fetchDynamoDB(ctx context.Context, s scope) ([]model.Resource, error) {
	client := dynamodb.NewFromConfig(s.cfg)

	var names []string
	paginator := dynamodb.NewListTablesPaginator(client, &dynamodb.ListTablesInput{})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		names = append(names, page.TableNames...)
	}

	results := make([]*model.Resource, len(names))
	idx := make(map[string]int, len(names))
	for i, n := range names {
		idx[n] = i
	}
	forEach(names, 8, func(name string) {
		out, err := client.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: awssdk.String(name)})
		if err != nil || out.Table == nil {
			return
		}
		r := tableToResource(s, *out.Table)
		results[idx[name]] = &r
	})

	resources := make([]model.Resource, 0, len(names))
	for _, r := range results {
		if r != nil {
			resources = append(resources, *r)
		}
	}
	return resources, nil
}

func tableToResource(s scope, t types.TableDescription) model.Resource {
	name := awssdk.ToString(t.TableName)
	r := s.resource(model.CategoryDatabase, "dynamodb-table", name, "")
	r.ARN = awssdk.ToString(t.TableArn)
	r.Status = string(t.TableStatus)

	r.Health = model.HealthUnknown
	switch t.TableStatus {
	case types.TableStatusActive:
		r.Health = model.HealthOK
	case types.TableStatusCreating, types.TableStatusUpdating:
		r.Health = model.HealthWarn
	case types.TableStatusDeleting, types.TableStatusInaccessibleEncryptionCredentials, types.TableStatusArchiving:
		r.Health = model.HealthDown
	}

	billingMode := "PROVISIONED"
	if t.BillingModeSummary != nil {
		billingMode = string(t.BillingModeSummary.BillingMode)
	}

	capacity := ""
	if billingMode == string(types.BillingModePayPerRequest) {
		capacity = "on-demand"
	} else if t.ProvisionedThroughput != nil {
		read := awssdk.ToInt64(t.ProvisionedThroughput.ReadCapacityUnits)
		write := awssdk.ToInt64(t.ProvisionedThroughput.WriteCapacityUnits)
		capacity = strconv.FormatInt(read, 10) + " RCU / " + strconv.FormatInt(write, 10) + " WCU"
	}

	itemCount := ""
	if t.ItemCount != nil {
		itemCount = strconv.FormatInt(*t.ItemCount, 10)
	}

	size := ""
	if t.TableSizeBytes != nil {
		size = strconv.FormatInt(*t.TableSizeBytes/(1024*1024), 10) + " MB"
	}

	stream := ""
	if t.StreamSpecification != nil && awssdk.ToBool(t.StreamSpecification.StreamEnabled) {
		stream = string(t.StreamSpecification.StreamViewType)
	}
	// Event source mappings name the stream; it resolves to the table.
	if a := awssdk.ToString(t.LatestStreamArn); a != "" {
		r.Aliases = append(r.Aliases, a)
	}

	r.Details = []model.Detail{
		{Label: "Billing Mode", Value: billingMode},
		{Label: "Capacity", Value: capacity},
		{Label: "Item Count", Value: itemCount},
		{Label: "Size", Value: size},
		{Label: "Stream", Value: stream},
		{Label: "Global Replicas", Value: strconv.Itoa(len(t.Replicas))},
		{Label: "Created", Value: formatTime(t.CreationDateTime)},
	}
	return r
}
