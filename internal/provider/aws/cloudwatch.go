package aws

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

const (
	// recentWindow is what CloudWatch can limit a list of metrics to.
	recentWindow = 3 * time.Hour
	// metricsPerCall is GetMetricData's limit. Calls are free to batch:
	// AWS bills per metric.
	metricsPerCall = 500
	// minorErrorRate is the share of failed invocations under which errors
	// are worth a look rather than broken.
	minorErrorRate = 0.01
)

// cloudWatch is the part of the CloudWatch API the checks use.
type cloudWatch interface {
	cloudwatch.DescribeAlarmsAPIClient
	cloudwatch.ListMetricsAPIClient
	cloudwatch.GetMetricDataAPIClient
}

// Diagnose reads firing alarms and Lambda errors in every region where
// the account has resources.
func (p *Provider) Diagnose(ctx context.Context, account model.Account, resources []model.Resource, window time.Duration, budget *provider.Budget) provider.Diagnosis {
	byRegion := map[string][]model.Resource{}
	for _, r := range resources {
		byRegion[r.Region] = append(byRegion[r.Region], r)
	}

	var d provider.Diagnosis
	for _, region := range p.regionsFor(account.Name) {
		if len(byRegion[region]) == 0 {
			continue // not enabled, or nothing there to check
		}
		cfg, err := p.loadConfig(ctx, account.Name, region)
		if err != nil {
			d.Failures = append(d.Failures, region+": "+errSummary(err))
			continue
		}
		diagnoseRegion(ctx, cloudwatch.NewFromConfig(cfg), account.Name, region, byRegion[region], window, budget, &d)
	}
	return d
}

func diagnoseRegion(ctx context.Context, cw cloudWatch, account, region string, resources []model.Resource, window time.Duration, budget *provider.Budget, d *provider.Diagnosis) {
	alarms, err := firingAlarms(ctx, cw, account, region, resources)
	d.Problems = append(d.Problems, alarms...)
	if err != nil {
		d.Failures = append(d.Failures, "alarms ("+region+"): "+errSummary(err))
	}

	functions := map[string]model.Resource{}
	for _, r := range resources {
		if r.Type == "lambda-function" {
			functions[r.ID] = r
		}
	}
	if len(functions) == 0 {
		return
	}
	if err := lambdaErrors(ctx, cw, region, functions, window, budget, d); err != nil {
		d.Failures = append(d.Failures, "Lambda metrics ("+region+"): "+errSummary(err))
	}
}

// firingAlarms lists alarms in the ALARM state, attached to the resource
// they watch when it was scanned.
func firingAlarms(ctx context.Context, cw cloudWatch, account, region string, resources []model.Resource) ([]model.Problem, error) {
	var out []model.Problem
	add := func(name, text string, dims []types.Dimension) {
		// Target tracking creates alarms to trigger scaling. Its low-usage
		// one sits in ALARM whenever a service is at minimum capacity.
		if strings.HasPrefix(name, "TargetTracking-") {
			return
		}
		if r := alarmResource(resources, dims); r != nil {
			out = append(out, model.NewProblem(*r, model.SeverityCritical, "alarm "+name+text))
			return
		}
		out = append(out, model.Problem{
			Severity: model.SeverityCritical, Subject: name, Type: "cloudwatch-alarm",
			Account: account, Region: region, Text: "alarm is firing" + text,
		})
	}

	p := cloudwatch.NewDescribeAlarmsPaginator(cw, &cloudwatch.DescribeAlarmsInput{
		StateValue: types.StateValueAlarm,
		// Without this, only metric alarms are returned.
		AlarmTypes: []types.AlarmType{types.AlarmTypeMetricAlarm, types.AlarmTypeCompositeAlarm},
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return out, err
		}
		for _, a := range page.MetricAlarms {
			add(awssdk.ToString(a.AlarmName), since(a.StateTransitionedTimestamp, a.StateUpdatedTimestamp), a.Dimensions)
		}
		for _, a := range page.CompositeAlarms {
			add(awssdk.ToString(a.AlarmName), since(a.StateTransitionedTimestamp, a.StateUpdatedTimestamp), nil)
		}
	}
	return out, nil
}

// since renders when an alarm started firing, from the first time set.
func since(ts ...*time.Time) string {
	for _, t := range ts {
		if t != nil && !t.IsZero() {
			return " since " + t.Local().Format("Jan 2 15:04")
		}
	}
	return ""
}

// alarmDimensions maps the metric dimension that names a resource to the
// resource types it can name.
var alarmDimensions = map[string]string{
	"FunctionName":         "lambda-function",
	"QueueName":            "sqs-queue",
	"TopicName":            "sns-topic",
	"TableName":            "dynamodb-table",
	"StateMachineArn":      "state-machine",
	"StreamName":           "kinesis-stream",
	"ApiName":              "apigateway-rest",
	"ApiId":                "apigateway-http",
	"DBInstanceIdentifier": "rds-instance",
	"CacheClusterId":       "elasticache-cluster",
	"InstanceId":           "ec2-instance",
	"ServiceName":          "ecs-service",
}

func alarmResource(resources []model.Resource, dims []types.Dimension) *model.Resource {
	for _, d := range dims {
		typ, ok := alarmDimensions[awssdk.ToString(d.Name)]
		if !ok {
			continue
		}
		v := awssdk.ToString(d.Value)
		var found *model.Resource
		for i := range resources {
			r := &resources[i]
			if r.Type != typ || (r.ID != v && r.Name != v && r.ARN != v) {
				continue
			}
			if found != nil {
				found = nil // two ECS services may share a name: do not guess
				break
			}
			found = r
		}
		if found != nil {
			return found
		}
	}
	return nil
}

// lambdaErrors finds functions with errors or throttles in the last window.
// To keep the bill down it first asks which functions were active at all,
// which is not billed per metric, and reads the number of invocations only
// for the ones that failed.
func lambdaErrors(ctx context.Context, cw cloudWatch, region string, functions map[string]model.Resource, window time.Duration, budget *provider.Budget, d *provider.Diagnosis) error {
	skipped := 0
	read := func(metric string, names []string) (map[string]float64, error) {
		n := budget.Take(len(names))
		skipped += len(names) - n
		d.Metrics += n
		return lambdaSums(ctx, cw, metric, names[:n], window)
	}

	var active [2][]string
	for i, metric := range []string{"Errors", "Throttles"} {
		names, err := activeFunctions(ctx, cw, metric, functions, window)
		if err != nil {
			return err
		}
		active[i] = names
	}
	errs, err := read("Errors", active[0])
	if err != nil {
		return err
	}
	throttles, err := read("Throttles", active[1])
	if err != nil {
		return err
	}

	var failing []string
	for _, name := range active[0] {
		if errs[name] > 0 {
			failing = append(failing, name)
		}
	}
	// Without the invocations there is no rate, but the errors still count.
	invocations, rateErr := read("Invocations", failing)

	for _, name := range failing {
		n := errs[name]
		text := count(n, "error", "errors")
		pr := model.NewProblem(functions[name], model.SeverityCritical, "")
		if inv := invocations[name]; inv > 0 {
			rate := min(n/inv, 1)
			text += " (" + percent(rate) + " of invocations)"
			pr.Weight = rate
			if rate < minorErrorRate {
				pr.Severity = model.SeverityWarn
			}
		}
		pr.Text = text + " in the " + model.LastSpan(window)
		d.Problems = append(d.Problems, pr)
	}
	for _, name := range active[1] {
		if n := throttles[name]; n > 0 {
			d.Problems = append(d.Problems, model.NewProblem(functions[name], model.SeverityCritical,
				"throttled "+count(n, "time", "times")+" in the "+model.LastSpan(window)))
		}
	}
	if skipped > 0 {
		d.Notes = append(d.Notes, fmt.Sprintf("%d Lambda metrics in %s were not read: the limit per check was reached", skipped, region))
	}
	return rateErr
}

// activeFunctions lists the scanned functions that may have published
// metric within window: those active in about the last three hours if that
// covers it, or else in the last two weeks.
func activeFunctions(ctx context.Context, cw cloudWatch, metric string, functions map[string]model.Resource, window time.Duration) ([]string, error) {
	seen := map[string]bool{}
	in := &cloudwatch.ListMetricsInput{
		Namespace:  awssdk.String("AWS/Lambda"),
		MetricName: awssdk.String(metric),
		Dimensions: []types.DimensionFilter{{Name: awssdk.String("FunctionName")}},
	}
	if window <= recentWindow {
		in.RecentlyActive = types.RecentlyActivePt3h
	}
	p := cloudwatch.NewListMetricsPaginator(cw, in)
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, m := range page.Metrics {
			// More dimensions mean one alias or version of the function,
			// which its own metric already includes.
			if len(m.Dimensions) != 1 {
				continue
			}
			name := awssdk.ToString(m.Dimensions[0].Value)
			if _, ok := functions[name]; ok {
				seen[name] = true
			}
		}
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	return names, nil
}

// lambdaSums totals a metric over the last window for each function.
func lambdaSums(ctx context.Context, cw cloudWatch, metric string, names []string, window time.Duration) (map[string]float64, error) {
	// Hourly values keep a week of 500 metrics within one response.
	period := int32(3600)
	if window <= time.Hour {
		period = 300
	}
	sums := make(map[string]float64, len(names))
	end := time.Now()
	for _, batch := range chunks(names, metricsPerCall) {
		queries := make([]types.MetricDataQuery, len(batch))
		for i, name := range batch {
			queries[i] = types.MetricDataQuery{
				Id: awssdk.String("m" + strconv.Itoa(i)),
				MetricStat: &types.MetricStat{
					Metric: &types.Metric{
						Namespace:  awssdk.String("AWS/Lambda"),
						MetricName: awssdk.String(metric),
						Dimensions: []types.Dimension{{Name: awssdk.String("FunctionName"), Value: awssdk.String(name)}},
					},
					Period: awssdk.Int32(period),
					Stat:   awssdk.String("Sum"),
				},
			}
		}
		p := cloudwatch.NewGetMetricDataPaginator(cw, &cloudwatch.GetMetricDataInput{
			StartTime:         awssdk.Time(end.Add(-window)),
			EndTime:           awssdk.Time(end),
			MetricDataQueries: queries,
		})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				return sums, err
			}
			for _, res := range page.MetricDataResults {
				i, err := strconv.Atoi(strings.TrimPrefix(awssdk.ToString(res.Id), "m"))
				if err != nil || i < 0 || i >= len(batch) {
					continue
				}
				for _, v := range res.Values {
					sums[batch[i]] += v
				}
			}
		}
	}
	return sums, nil
}

func count(n float64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.FormatFloat(n, 'f', 0, 64) + " " + many
}

// percent renders a rate without rounding a small one down to 0%.
func percent(rate float64) string {
	p := rate * 100
	switch {
	case p < 0.1:
		return "under 0.1%"
	case p < 10:
		return strconv.FormatFloat(p, 'f', 1, 64) + "%"
	}
	return strconv.FormatFloat(p, 'f', 0, 64) + "%"
}
