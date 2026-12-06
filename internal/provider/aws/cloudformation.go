package aws

import (
	"context"
	"strings"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// fetchStacks lists live CloudFormation stacks (CDK and SAM deploy through
// them too). Their outputs often hold the endpoints and names an
// application exposes; resources they created carry an
// aws:cloudformation:stack-name tag pointing back here.
func fetchStacks(ctx context.Context, s scope) ([]model.Resource, error) {
	client := cloudformation.NewFromConfig(s.cfg)
	var resources []model.Resource
	p := cloudformation.NewDescribeStacksPaginator(client, &cloudformation.DescribeStacksInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, st := range page.Stacks {
			resources = append(resources, stackToResource(s, st))
		}
	}
	return resources, nil
}

func stackToResource(s scope, st types.Stack) model.Resource {
	r := s.resource(model.CategoryStacks, "cfn-stack", awssdk.ToString(st.StackName), "")
	r.ARN = awssdk.ToString(st.StackId)
	r.Status = string(st.StackStatus)
	r.Health = stackHealth(r.Status)

	if len(st.Tags) > 0 {
		r.Tags = map[string]string{}
		for _, t := range st.Tags {
			r.Tags[awssdk.ToString(t.Key)] = awssdk.ToString(t.Value)
		}
	}

	drift := ""
	if st.DriftInformation != nil {
		drift = string(st.DriftInformation.StackDriftStatus)
	}
	parent := ""
	if st.ParentId != nil {
		// ParentId is a stack ARN: …:stack/name/uuid — keep the name.
		if seg := strings.Split(awssdk.ToString(st.ParentId), "/"); len(seg) >= 2 {
			parent = seg[1]
		}
	}
	r.Details = []model.Detail{
		{Label: "Description", Value: awssdk.ToString(st.Description)},
		{Label: "Status Reason", Value: awssdk.ToString(st.StackStatusReason)},
		{Label: "Drift", Value: drift},
		{Label: "Parent Stack", Value: parent},
		{Label: "Created", Value: formatTime(st.CreationTime)},
		{Label: "Last Updated", Value: formatTime(st.LastUpdatedTime)},
	}
	for _, o := range st.Outputs {
		r.Details = append(r.Details, model.Detail{
			Label: "Output " + awssdk.ToString(o.OutputKey),
			Value: awssdk.ToString(o.OutputValue),
		})
	}
	relTo(&r.Relations, model.RelUsesRole, awssdk.ToString(st.RoleARN), "deploy role")
	return r
}

func stackHealth(status string) model.Health {
	switch {
	case strings.HasSuffix(status, "_FAILED"), status == "ROLLBACK_COMPLETE", status == "UPDATE_ROLLBACK_COMPLETE":
		return model.HealthDown
	case strings.HasSuffix(status, "_IN_PROGRESS"):
		return model.HealthWarn
	case strings.HasSuffix(status, "_COMPLETE"):
		return model.HealthOK
	}
	return model.HealthUnknown
}
