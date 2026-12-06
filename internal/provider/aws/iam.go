package aws

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/iam/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// fetchRoles lists IAM roles with who may assume them. Instance profile
// ARNs are attached as aliases of their role, so an EC2 instance's
// profile resolves to the role it grants.
func fetchRoles(ctx context.Context, s scope) ([]model.Resource, error) {
	client := iam.NewFromConfig(s.cfg)

	var resources []model.Resource
	byName := map[string]int{}
	p := iam.NewListRolesPaginator(client, &iam.ListRolesInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, role := range page.Roles {
			byName[awssdk.ToString(role.RoleName)] = len(resources)
			resources = append(resources, roleToResource(s, role))
		}
	}

	profiles := iam.NewListInstanceProfilesPaginator(client, &iam.ListInstanceProfilesInput{})
	for profiles.HasMorePages() {
		page, err := profiles.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, ip := range page.InstanceProfiles {
			for _, role := range ip.Roles {
				if i, ok := byName[awssdk.ToString(role.RoleName)]; ok {
					resources[i].Aliases = append(resources[i].Aliases, awssdk.ToString(ip.Arn))
				}
			}
		}
	}
	return resources, nil
}

func roleToResource(s scope, role types.Role) model.Resource {
	name := awssdk.ToString(role.RoleName)
	r := s.resource(model.CategoryIAM, "iam-role", name, "")
	r.ARN = awssdk.ToString(role.Arn)
	r.Status = "active"
	r.Health = model.HealthOK
	r.Tags = iamTags(role.Tags)

	path := awssdk.ToString(role.Path)
	kind := "custom"
	if strings.HasPrefix(path, "/aws-service-role/") {
		kind = "service-linked"
	}
	r.Details = []model.Detail{
		{Label: "Kind", Value: kind},
		{Label: "Path", Value: path},
		{Label: "Trusted By", Value: strings.Join(trustedPrincipals(awssdk.ToString(role.AssumeRolePolicyDocument)), ", ")},
		{Label: "Max Session", Value: strconv.Itoa(int(awssdk.ToInt32(role.MaxSessionDuration))/3600) + "h"},
		{Label: "Description", Value: awssdk.ToString(role.Description)},
		{Label: "Created", Value: formatTime(role.CreateDate)},
	}
	return r
}

// trustedPrincipals lists the principals a trust policy lets assume the
// role: services (lambda.amazonaws.com), accounts, federated providers.
func trustedPrincipals(doc string) []string {
	if decoded, err := url.QueryUnescape(doc); err == nil {
		doc = decoded
	}
	var policy struct {
		Statement []struct {
			Effect    string
			Principal any
		}
	}
	if json.Unmarshal([]byte(doc), &policy) != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, st := range policy.Statement {
		if st.Effect != "Allow" {
			continue
		}
		switch p := st.Principal.(type) {
		case string:
			seen[p] = true
		case map[string]any:
			for _, v := range p {
				for _, s := range stringOrList(v) {
					seen[s] = true
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func stringOrList(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		var out []string
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func iamTags(tags []types.Tag) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[awssdk.ToString(t.Key)] = awssdk.ToString(t.Value)
	}
	return m
}
