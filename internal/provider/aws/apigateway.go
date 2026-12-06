package aws

import (
	"context"
	"regexp"
	"sort"
	"strings"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	agtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	agv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// fetchRestAPIs lists REST APIs (API Gateway v1) and follows each method's
// integration to the Lambda, HTTP endpoint or AWS service behind it.
func fetchRestAPIs(ctx context.Context, s scope) ([]model.Resource, error) {
	client := apigateway.NewFromConfig(s.cfg)

	var apis []agtypes.RestApi
	p := apigateway.NewGetRestApisPaginator(client, &apigateway.GetRestApisInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		apis = append(apis, page.Items...)
	}

	resources := make([]model.Resource, len(apis))
	idx := map[string]int{}
	for i, a := range apis {
		idx[awssdk.ToString(a.Id)] = i
		resources[i] = restAPIToResource(s, a)
	}
	forEach(apis, 4, func(a agtypes.RestApi) {
		r := &resources[idx[awssdk.ToString(a.Id)]]
		routes := 0
		rp := apigateway.NewGetResourcesPaginator(client, &apigateway.GetResourcesInput{
			RestApiId: a.Id,
			Embed:     []string{"methods"},
		})
		for rp.HasMorePages() {
			page, err := rp.NextPage(ctx)
			if err != nil {
				return
			}
			for _, res := range page.Items {
				methods := make([]string, 0, len(res.ResourceMethods))
				for m := range res.ResourceMethods {
					methods = append(methods, m)
				}
				sort.Strings(methods)
				for _, m := range methods {
					routes++
					method := res.ResourceMethods[m]
					if method.MethodIntegration == nil {
						continue
					}
					via := m + " " + awssdk.ToString(res.Path)
					addIntegration(s, &r.Relations, awssdk.ToString(method.MethodIntegration.Uri), via)
				}
			}
		}
		r.Details = append(r.Details, model.Detail{Label: "Routes", Value: itoa(routes)})
	})
	return resources, nil
}

func restAPIToResource(s scope, a agtypes.RestApi) model.Resource {
	id := awssdk.ToString(a.Id)
	r := s.resource(model.CategoryNetwork, "apigateway-rest", id, awssdk.ToString(a.Name))
	r.ARN = s.arn("apigateway", s.region, "/restapis/"+id)
	r.Status = "available"
	r.Health = model.HealthOK
	r.Tags = a.Tags
	r.Aliases = []string{id + ".execute-api." + s.region + ".amazonaws.com"}

	endpoint := ""
	if a.EndpointConfiguration != nil {
		types := make([]string, len(a.EndpointConfiguration.Types))
		for i, t := range a.EndpointConfiguration.Types {
			types[i] = string(t)
		}
		endpoint = strings.Join(types, ", ")
	}
	if !strings.Contains(endpoint, "PRIVATE") {
		r.Exposure = "public REST API"
		if endpoint != "" {
			r.Exposure += " (" + strings.ToLower(endpoint) + ")"
		}
	}
	r.Details = []model.Detail{
		{Label: "Endpoint Type", Value: endpoint},
		{Label: "Invoke URL", Value: "https://" + r.Aliases[0]},
		{Label: "Description", Value: awssdk.ToString(a.Description)},
		{Label: "Created", Value: formatTime(a.CreatedDate)},
	}
	return r
}

// fetchHTTPAPIs lists HTTP and WebSocket APIs (API Gateway v2) and their
// integrations.
func fetchHTTPAPIs(ctx context.Context, s scope) ([]model.Resource, error) {
	client := apigatewayv2.NewFromConfig(s.cfg)

	var apis []agv2types.Api
	var next *string
	for {
		page, err := client.GetApis(ctx, &apigatewayv2.GetApisInput{NextToken: next})
		if err != nil {
			return nil, err
		}
		apis = append(apis, page.Items...)
		if next = page.NextToken; next == nil {
			break
		}
	}

	resources := make([]model.Resource, len(apis))
	idx := map[string]int{}
	for i, a := range apis {
		idx[awssdk.ToString(a.ApiId)] = i
		resources[i] = httpAPIToResource(s, a)
	}
	forEach(apis, 4, func(a agv2types.Api) {
		r := &resources[idx[awssdk.ToString(a.ApiId)]]
		var next *string
		for {
			page, err := client.GetIntegrations(ctx, &apigatewayv2.GetIntegrationsInput{ApiId: a.ApiId, NextToken: next})
			if err != nil {
				return
			}
			for _, in := range page.Items {
				via := "integration " + awssdk.ToString(in.IntegrationId)
				addIntegration(s, &r.Relations, awssdk.ToString(in.IntegrationUri), via)
				// AWS service integrations (SQS-SendMessage, StepFunctions-
				// StartExecution, …) name their target in request parameters.
				for _, v := range in.RequestParameters {
					if strings.HasPrefix(v, "arn:") || strings.Contains(v, "://sqs.") {
						relTo(&r.Relations, model.RelInvokes, v, via+" "+awssdk.ToString(in.IntegrationSubtype))
					}
				}
			}
			if next = page.NextToken; next == nil {
				return
			}
		}
	})
	return resources, nil
}

func httpAPIToResource(s scope, a agv2types.Api) model.Resource {
	id := awssdk.ToString(a.ApiId)
	typ := "apigateway-http"
	if a.ProtocolType == agv2types.ProtocolTypeWebsocket {
		typ = "apigateway-websocket"
	}
	r := s.resource(model.CategoryNetwork, typ, id, awssdk.ToString(a.Name))
	r.ARN = s.arn("apigateway", s.region, "/apis/"+id)
	r.Status = "available"
	r.Health = model.HealthOK
	r.Tags = a.Tags
	endpoint := awssdk.ToString(a.ApiEndpoint)
	if endpoint != "" {
		r.Aliases = []string{endpoint}
	}
	// With the default endpoint disabled the API is only reachable through
	// a custom domain, which cloudlume does not list yet.
	if !awssdk.ToBool(a.DisableExecuteApiEndpoint) {
		r.Exposure = "public " + strings.ToLower(string(a.ProtocolType)) + " API"
	}
	r.Details = []model.Detail{
		{Label: "Protocol", Value: string(a.ProtocolType)},
		{Label: "Endpoint", Value: endpoint},
		{Label: "Default Endpoint", Value: yesNo(!awssdk.ToBool(a.DisableExecuteApiEndpoint))},
		{Label: "Description", Value: awssdk.ToString(a.Description)},
		{Label: "Created", Value: formatTime(a.CreatedDate)},
	}
	return r
}

var (
	// arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/<lambda arn>/invocations
	lambdaURIRE = regexp.MustCompile(`functions/(arn:[^/]+)/invocations`)
	// arn:aws:apigateway:us-east-1:sqs:path/123456789012/queue-name
	sqsURIRE = regexp.MustCompile(`^arn:([^:]+):apigateway:([^:]+):sqs:path/(\d+)/([^/?]+)`)
)

// addIntegration records where an API Gateway integration URI sends
// requests: a Lambda, an SQS queue, a load balancer listener or an HTTP
// endpoint.
func addIntegration(s scope, rs *[]model.Relation, uri, via string) {
	switch {
	case uri == "":
	case lambdaURIRE.MatchString(uri):
		relTo(rs, model.RelInvokes, lambdaURIRE.FindStringSubmatch(uri)[1], via)
	case sqsURIRE.MatchString(uri):
		m := sqsURIRE.FindStringSubmatch(uri)
		relTo(rs, model.RelInvokes, "arn:"+m[1]+":sqs:"+m[2]+":"+m[3]+":"+m[4], via)
	default: // load balancer listener ARN, Cloud Map service or HTTP URL
		relTo(rs, model.RelRoutesTo, uri, via)
	}
}
