package aws

import (
	"context"
	"strconv"
	"strings"
	"sync"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// How a trigger's relation says where it was found. problems.go reads the
// state back from it.
const (
	mappingVia     = "event source mapping"
	mappingFailing = mappingVia + " (failing: "
)

func fetchLambda(ctx context.Context, s scope) ([]model.Resource, error) {
	client := lambda.NewFromConfig(s.cfg)

	var resources []model.Resource
	byARN := map[string]int{}
	paginator := lambda.NewListFunctionsPaginator(client, &lambda.ListFunctionsInput{})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, fn := range page.Functions {
			r := functionToResource(s, fn)
			byARN[r.ARN] = len(resources)
			resources = append(resources, r)
		}
	}

	// Function URLs are HTTPS endpoints straight into a function, often
	// with no auth: an entry point that no API or load balancer shows.
	urlErr := addFunctionURLs(ctx, client, resources)

	// Event source mappings are how queues, streams and tables invoke a
	// function; the function's own config does not mention them.
	mappings := lambda.NewListEventSourceMappingsPaginator(client, &lambda.ListEventSourceMappingsInput{})
	for mappings.HasMorePages() {
		page, err := mappings.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, m := range page.EventSourceMappings {
			i, ok := byARN[unqualifiedFunctionARN(awssdk.ToString(m.FunctionArn))]
			if !ok {
				continue
			}
			via := mappingVia
			if st := awssdk.ToString(m.State); st != "" && st != "Enabled" {
				via += " (" + st + ")"
			} else if res, failing := strings.CutPrefix(awssdk.ToString(m.LastProcessingResult), "PROBLEM: "); failing {
				via = mappingFailing + res + ")"
			}
			relFrom(&resources[i].Relations, model.RelTriggers, awssdk.ToString(m.EventSourceArn), via)
			if m.DestinationConfig != nil && m.DestinationConfig.OnFailure != nil {
				relTo(&resources[i].Relations, model.RelDeadLetters,
					awssdk.ToString(m.DestinationConfig.OnFailure.Destination), "mapping on-failure")
			}
		}
	}
	return resources, urlErr
}

// addFunctionURLs records each function's URLs as aliases and its
// exposure. It returns the first error, after trying every function.
func addFunctionURLs(ctx context.Context, client *lambda.Client, resources []model.Resource) error {
	var mu sync.Mutex
	var firstErr error
	idx := make([]int, len(resources))
	for i := range idx {
		idx[i] = i
	}
	forEach(idx, 4, func(i int) {
		r := &resources[i]
		out, err := client.ListFunctionUrlConfigs(ctx, &lambda.ListFunctionUrlConfigsInput{FunctionName: awssdk.String(r.ARN)})
		if err != nil {
			mu.Lock()
			if firstErr == nil {
				firstErr = err
			}
			mu.Unlock()
			return
		}
		var auths []string
		for _, u := range out.FunctionUrlConfigs {
			url := awssdk.ToString(u.FunctionUrl)
			r.Aliases = append(r.Aliases, url)
			r.Details = append(r.Details, model.Detail{Label: "Function URL", Value: url + " (auth " + string(u.AuthType) + ")"})
			auths = append(auths, string(u.AuthType))
		}
		if len(auths) > 0 {
			r.Exposure = "function URL, auth " + strings.Join(auths, "/")
		}
	})
	return firstErr
}

// unqualifiedFunctionARN drops a version or alias suffix
// (…:function:name:prod → …:function:name).
func unqualifiedFunctionARN(arn string) string {
	colons := 0
	for i := 0; i < len(arn); i++ {
		if arn[i] == ':' {
			colons++
			if colons == 7 {
				return arn[:i]
			}
		}
	}
	return arn
}

func functionToResource(s scope, fn types.FunctionConfiguration) model.Resource {
	name := awssdk.ToString(fn.FunctionName)
	r := s.resource(model.CategoryLambda, "lambda-function", name, "")
	r.ARN = awssdk.ToString(fn.FunctionArn)

	// ListFunctions only reliably populates State around creation/config
	// updates — most steady-state functions report it empty. Fall back to
	// LastUpdateStatus (deployment outcome), then to a plain "active"
	// assumption, so a resource is never left with a blank status.
	r.Status = string(fn.State)
	switch fn.State {
	case types.StateActive:
		r.Health = model.HealthOK
	case types.StatePending:
		r.Health = model.HealthWarn
	case types.StateFailed, types.StateInactive:
		r.Health = model.HealthDown
	default:
		switch fn.LastUpdateStatus {
		case types.LastUpdateStatusSuccessful:
			r.Status, r.Health = "active", model.HealthOK
		case types.LastUpdateStatusInProgress:
			r.Status, r.Health = "updating", model.HealthWarn
		case types.LastUpdateStatusFailed:
			r.Status, r.Health = "update failed", model.HealthDown
		default:
			r.Status, r.Health = "active", model.HealthOK
		}
	}

	memory := ""
	if fn.MemorySize != nil {
		memory = strconv.Itoa(int(*fn.MemorySize)) + " MB"
	}
	timeout := ""
	if fn.Timeout != nil {
		timeout = strconv.Itoa(int(*fn.Timeout)) + "s"
	}
	runtime := string(fn.Runtime)
	if runtime == "" && fn.PackageType == types.PackageTypeImage {
		runtime = "container image"
	}
	envVars := ""
	if fn.Environment != nil && len(fn.Environment.Variables) > 0 {
		// Only the count: values routinely hold secrets.
		envVars = strconv.Itoa(len(fn.Environment.Variables))
	}

	r.Details = []model.Detail{
		{Label: "Runtime", Value: runtime},
		{Label: "Architecture", Value: archs(fn.Architectures)},
		{Label: "Memory", Value: memory},
		{Label: "Timeout", Value: timeout},
		{Label: "Handler", Value: awssdk.ToString(fn.Handler)},
		{Label: "Env Variables", Value: envVars},
		{Label: "Layers", Value: strconv.Itoa(len(fn.Layers))},
		{Label: "Last Modified", Value: awssdk.ToString(fn.LastModified)},
		{Label: "Last Deploy", Value: string(fn.LastUpdateStatus)},
	}

	if fn.LoggingConfig != nil {
		if g := awssdk.ToString(fn.LoggingConfig.LogGroup); g != "" && g != defaultLogGroup(name) {
			r.Details = append(r.Details, model.Detail{Label: logGroupLabel, Value: g})
		}
	}

	relTo(&r.Relations, model.RelUsesRole, awssdk.ToString(fn.Role), "execution role")
	if fn.VpcConfig != nil {
		for _, sn := range fn.VpcConfig.SubnetIds {
			relTo(&r.Relations, model.RelInNetwork, subnetARN(s, sn), "subnet")
		}
		for _, sg := range fn.VpcConfig.SecurityGroupIds {
			relTo(&r.Relations, model.RelSecuredBy, sgARN(s, sg), "")
		}
	}
	if fn.DeadLetterConfig != nil {
		relTo(&r.Relations, model.RelDeadLetters, awssdk.ToString(fn.DeadLetterConfig.TargetArn), "async DLQ")
	}
	return r
}

func archs(as []types.Architecture) string {
	out := ""
	for i, a := range as {
		if i > 0 {
			out += ", "
		}
		out += string(a)
	}
	return out
}
