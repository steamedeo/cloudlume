package aws

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/aws/aws-sdk-go-v2/service/kinesis"
	"github.com/aws/aws-sdk-go-v2/service/sfn"
	sfntypes "github.com/aws/aws-sdk-go-v2/service/sfn/types"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

// fetchQueues lists SQS queues with their depth and redrive policy. A
// queue that some other queue dead-letters to is flagged when it holds
// messages: that is failed work waiting for someone to look at it.
func fetchQueues(ctx context.Context, s scope) ([]model.Resource, error) {
	client := sqs.NewFromConfig(s.cfg)

	var urls []string
	p := sqs.NewListQueuesPaginator(client, &sqs.ListQueuesInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		urls = append(urls, page.QueueUrls...)
	}

	results := make([]*model.Resource, len(urls))
	idx := make(map[string]int, len(urls))
	for i, u := range urls {
		idx[u] = i
	}
	forEach(urls, 8, func(url string) {
		out, err := client.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
			QueueUrl:       awssdk.String(url),
			AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameAll},
		})
		if err != nil {
			return
		}
		r := queueToResource(s, url, out.Attributes)
		results[idx[url]] = &r
	})

	var resources []model.Resource
	dlqs := map[string]bool{}
	for _, r := range results {
		if r == nil {
			continue
		}
		resources = append(resources, *r)
		for _, rel := range r.Relations {
			if rel.Kind == model.RelDeadLetters {
				dlqs[rel.Target] = true
			}
		}
	}
	for i := range resources {
		r := &resources[i]
		if !dlqs[r.ARN] {
			continue
		}
		r.Details = append(r.Details, model.Detail{Label: "Role", Value: "dead-letter queue"})
		if n := detailValue(r.Details, "Messages"); n != "" && n != "0" {
			r.Status, r.Health = "DLQ: "+n+" msgs", model.HealthWarn
		}
	}
	return resources, nil
}

func queueToResource(s scope, url string, attrs map[string]string) model.Resource {
	name := url[strings.LastIndex(url, "/")+1:]
	r := s.resource(model.CategoryIntegration, "sqs-queue", name, "")
	r.ARN = attrs["QueueArn"]
	r.Aliases = []string{url}
	r.Status = "available"
	r.Health = model.HealthOK

	kind := "standard"
	if attrs["FifoQueue"] == "true" {
		kind = "FIFO"
	}
	r.Details = []model.Detail{
		{Label: "Kind", Value: kind},
		{Label: "Messages", Value: attrs["ApproximateNumberOfMessages"]},
		{Label: "In Flight Messages", Value: attrs["ApproximateNumberOfMessagesNotVisible"]},
		{Label: "Delayed Messages", Value: attrs["ApproximateNumberOfMessagesDelayed"]},
		{Label: "Visibility Timeout", Value: secs(attrs["VisibilityTimeout"])},
		{Label: "Retention", Value: secs(attrs["MessageRetentionPeriod"])},
		{Label: "URL", Value: url},
	}

	if rp := attrs["RedrivePolicy"]; rp != "" {
		var policy struct {
			DeadLetterTargetArn string `json:"deadLetterTargetArn"`
			MaxReceiveCount     any    `json:"maxReceiveCount"`
		}
		if json.Unmarshal([]byte(rp), &policy) == nil {
			via := ""
			if policy.MaxReceiveCount != nil {
				via = "after " + strings.Trim(jsonString(policy.MaxReceiveCount), `"`) + " receives"
			}
			relTo(&r.Relations, model.RelDeadLetters, policy.DeadLetterTargetArn, via)
		}
	}
	return r
}

// unconfirmedLabel is only set on topics that have such subscriptions.
const unconfirmedLabel = "Unconfirmed"

// fetchTopics lists SNS topics and links each to its subscribers.
func fetchTopics(ctx context.Context, s scope) ([]model.Resource, error) {
	client := sns.NewFromConfig(s.cfg)

	var resources []model.Resource
	byARN := map[string]int{}
	p := sns.NewListTopicsPaginator(client, &sns.ListTopicsInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, t := range page.Topics {
			arn := awssdk.ToString(t.TopicArn)
			r := s.resource(model.CategoryIntegration, "sns-topic", lastSegment(arn), "")
			r.ARN = arn
			r.Status = "available"
			r.Health = model.HealthOK
			byARN[arn] = len(resources)
			resources = append(resources, r)
		}
	}

	protocols := make([]map[string]int, len(resources))
	unconfirmed := make([]int, len(resources))
	subs := sns.NewListSubscriptionsPaginator(client, &sns.ListSubscriptionsInput{})
	for subs.HasMorePages() {
		page, err := subs.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, sub := range page.Subscriptions {
			i, ok := byARN[awssdk.ToString(sub.TopicArn)]
			if !ok {
				continue
			}
			proto := awssdk.ToString(sub.Protocol)
			if protocols[i] == nil {
				protocols[i] = map[string]int{}
			}
			protocols[i][proto]++
			if awssdk.ToString(sub.SubscriptionArn) == "PendingConfirmation" {
				unconfirmed[i]++
			}
			switch proto {
			case "email", "email-json", "sms":
				// People, not services: counted but not linked.
			default:
				relTo(&resources[i].Relations, model.RelPublishesTo, awssdk.ToString(sub.Endpoint), proto)
			}
		}
	}
	for i := range resources {
		resources[i].Details = []model.Detail{{Label: "Subscriptions", Value: countSummary(protocols[i])}}
		if unconfirmed[i] > 0 {
			resources[i].Details = append(resources[i].Details,
				model.Detail{Label: unconfirmedLabel, Value: strconv.Itoa(unconfirmed[i])})
		}
	}
	return resources, nil
}

// fetchEventBridge lists event buses and their rules, linking each rule to
// the bus it listens on and the targets it sends matching events to.
func fetchEventBridge(ctx context.Context, s scope) ([]model.Resource, error) {
	client := eventbridge.NewFromConfig(s.cfg)
	var resources []model.Resource

	var buses []ebtypes.EventBus
	var next *string
	for {
		page, err := client.ListEventBuses(ctx, &eventbridge.ListEventBusesInput{NextToken: next})
		if err != nil {
			return nil, err
		}
		buses = append(buses, page.EventBuses...)
		if next = page.NextToken; next == nil {
			break
		}
	}

	for _, b := range buses {
		name := awssdk.ToString(b.Name)
		r := s.resource(model.CategoryIntegration, "event-bus", name, "")
		r.ARN = awssdk.ToString(b.Arn)
		r.Status = "available"
		r.Health = model.HealthOK
		r.Details = []model.Detail{{Label: "Description", Value: awssdk.ToString(b.Description)}}
		resources = append(resources, r)

		var rules []ebtypes.Rule
		var next *string
		for {
			page, err := client.ListRules(ctx, &eventbridge.ListRulesInput{EventBusName: b.Name, NextToken: next})
			if err != nil {
				return resources, err
			}
			rules = append(rules, page.Rules...)
			if next = page.NextToken; next == nil {
				break
			}
		}

		ruleResources := make([]model.Resource, len(rules))
		type item struct {
			i    int
			rule ebtypes.Rule
		}
		items := make([]item, len(rules))
		for i, rule := range rules {
			items[i] = item{i, rule}
		}
		forEach(items, 6, func(it item) {
			rr := ruleToResource(s, it.rule, r.ARN)
			targets, err := client.ListTargetsByRule(ctx, &eventbridge.ListTargetsByRuleInput{
				Rule: it.rule.Name, EventBusName: b.Name,
			})
			if err == nil {
				for _, t := range targets.Targets {
					relTo(&rr.Relations, model.RelTargets, awssdk.ToString(t.Arn), "target "+awssdk.ToString(t.Id))
					if t.DeadLetterConfig != nil {
						relTo(&rr.Relations, model.RelDeadLetters, awssdk.ToString(t.DeadLetterConfig.Arn), "target "+awssdk.ToString(t.Id))
					}
				}
				rr.Details = append(rr.Details, model.Detail{Label: "Targets", Value: strconv.Itoa(len(targets.Targets))})
			}
			ruleResources[it.i] = rr
		})
		resources = append(resources, ruleResources...)
	}
	return resources, nil
}

func ruleToResource(s scope, rule ebtypes.Rule, busARN string) model.Resource {
	name := awssdk.ToString(rule.Name)
	r := s.resource(model.CategoryIntegration, "event-rule", awssdk.ToString(rule.EventBusName)+"/"+name, name)
	r.ARN = awssdk.ToString(rule.Arn)
	r.Status = strings.ToLower(string(rule.State))
	r.Health = model.HealthOK
	if rule.State == ebtypes.RuleStateDisabled {
		r.Health = model.HealthWarn
	}
	trigger := awssdk.ToString(rule.ScheduleExpression)
	if trigger == "" {
		trigger = compactJSON(awssdk.ToString(rule.EventPattern))
	}
	r.Details = []model.Detail{
		{Label: "Event Bus", Value: awssdk.ToString(rule.EventBusName)},
		{Label: "Trigger", Value: trigger},
		{Label: "Managed By", Value: awssdk.ToString(rule.ManagedBy)},
		{Label: "Description", Value: awssdk.ToString(rule.Description)},
	}
	relTo(&r.Relations, model.RelListensOn, busARN, "")
	relTo(&r.Relations, model.RelUsesRole, awssdk.ToString(rule.RoleArn), "")
	return r
}

// fetchStateMachines lists Step Functions state machines and reads each
// definition for the resources its states call.
func fetchStateMachines(ctx context.Context, s scope) ([]model.Resource, error) {
	client := sfn.NewFromConfig(s.cfg)

	var machines []sfntypes.StateMachineListItem
	p := sfn.NewListStateMachinesPaginator(client, &sfn.ListStateMachinesInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		machines = append(machines, page.StateMachines...)
	}

	resources := make([]model.Resource, len(machines))
	type item struct {
		i int
		m sfntypes.StateMachineListItem
	}
	items := make([]item, len(machines))
	for i, m := range machines {
		items[i] = item{i, m}
	}
	forEach(items, 6, func(it item) {
		arn := awssdk.ToString(it.m.StateMachineArn)
		r := s.resource(model.CategoryIntegration, "state-machine", awssdk.ToString(it.m.Name), "")
		r.ARN = arn
		r.Status = "active"
		r.Health = model.HealthOK
		r.Details = []model.Detail{
			{Label: "Type", Value: string(it.m.Type)},
			{Label: "Created", Value: formatTime(it.m.CreationDate)},
		}
		desc, err := client.DescribeStateMachine(ctx, &sfn.DescribeStateMachineInput{StateMachineArn: it.m.StateMachineArn})
		if err == nil {
			r.Status = strings.ToLower(string(desc.Status))
			if desc.Status != sfntypes.StateMachineStatusActive {
				r.Health = model.HealthWarn
			}
			relTo(&r.Relations, model.RelUsesRole, awssdk.ToString(desc.RoleArn), "")
			for _, target := range definitionTargets(s, awssdk.ToString(desc.Definition)) {
				relTo(&r.Relations, model.RelInvokes, target, "definition")
			}
		}
		resources[it.i] = r
	})
	return resources, nil
}

// definitionTargets collects the resource ARNs an Amazon States Language
// definition refers to: task Resources and integration Parameters such
// as FunctionName or QueueUrl. Step Functions' own service-integration
// pseudo-ARNs (arn:aws:states:::lambda:invoke) are skipped.
func definitionTargets(s scope, definition string) []string {
	var doc any
	if json.Unmarshal([]byte(definition), &doc) != nil {
		return nil
	}
	seen := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for _, child := range t {
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		case string:
			switch {
			case strings.HasPrefix(t, "arn:") && !strings.Contains(t, ":states:::"):
				seen[t] = true
			case strings.HasPrefix(t, "https://sqs."):
				seen[t] = true
			}
		}
	}
	walk(doc)
	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// fetchStreams lists Kinesis data streams.
func fetchStreams(ctx context.Context, s scope) ([]model.Resource, error) {
	client := kinesis.NewFromConfig(s.cfg)
	var resources []model.Resource
	p := kinesis.NewListStreamsPaginator(client, &kinesis.ListStreamsInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, st := range page.StreamSummaries {
			r := s.resource(model.CategoryIntegration, "kinesis-stream", awssdk.ToString(st.StreamName), "")
			r.ARN = awssdk.ToString(st.StreamARN)
			r.Status = strings.ToLower(string(st.StreamStatus))
			r.Health = model.HealthOK
			if r.Status != "active" {
				r.Health = model.HealthWarn
			}
			mode := ""
			if st.StreamModeDetails != nil {
				mode = string(st.StreamModeDetails.StreamMode)
			}
			r.Details = []model.Detail{
				{Label: "Mode", Value: mode},
				{Label: "Created", Value: formatTime(st.StreamCreationTimestamp)},
			}
			resources = append(resources, r)
		}
	}
	return resources, nil
}

func detailValue(ds []model.Detail, label string) string {
	for _, d := range ds {
		if d.Label == label {
			return d.Value
		}
	}
	return ""
}

func secs(v string) string {
	if v == "" {
		return ""
	}
	return v + "s"
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func compactJSON(s string) string {
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}
	return jsonString(v)
}

// countSummary renders {"lambda": 2, "sqs": 1} as "3 (lambda 2, sqs 1)".
func countSummary(counts map[string]int) string {
	if len(counts) == 0 {
		return "0"
	}
	keys := make([]string, 0, len(counts))
	total := 0
	for k, n := range counts {
		keys = append(keys, k)
		total += n
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + " " + strconv.Itoa(counts[k])
	}
	return strconv.Itoa(total) + " (" + strings.Join(parts, ", ") + ")"
}

func itoa(n int) string { return strconv.Itoa(n) }
