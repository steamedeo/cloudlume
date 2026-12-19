package aws

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

const lambdaPrefix = "arn:aws:lambda:us-east-1:111111111111:function:"

func function(name string, rels ...model.Relation) model.Resource {
	return model.Resource{
		Account: "prod", Region: "us-east-1", Type: "lambda-function", ID: name, Name: name,
		ARN: lambdaPrefix + name, Status: "active", Health: model.HealthOK, Relations: rels,
	}
}

func texts(ps []model.Problem) string {
	var out []string
	for _, p := range ps {
		mark := "! "
		if p.Severity == model.SeverityCritical {
			mark = "x "
		}
		out = append(out, mark+p.Subject+": "+p.Text)
	}
	return strings.Join(out, "\n")
}

func TestKnownProblems(t *testing.T) {
	queue := "arn:aws:sqs:us-east-1:111111111111:jobs"
	trigger := func(via string) model.Relation {
		return model.Relation{Kind: model.RelTriggers, Target: queue, Via: via, Incoming: true}
	}
	res := func(typ, status string, health model.Health, ds ...model.Detail) model.Resource {
		return model.Resource{Type: typ, Name: "r", ID: "r", ARN: "r", Status: status, Health: health, Details: ds}
	}
	for _, c := range []struct {
		r    model.Resource
		want string
	}{
		{function("f", trigger(mappingVia)), ""},
		{function("f", trigger(mappingVia+" (Enabling)")), ""},
		{function("f", trigger(mappingVia+" (Disabled)")), "! f: trigger from jobs is disabled"},
		{function("f", trigger(mappingFailing+"Function call failed)")), "x f: trigger from jobs is failing: Function call failed"},
		{res("sqs-queue", "available", model.HealthOK), ""},
		{res("sqs-queue", "DLQ: 1 msgs", model.HealthWarn, model.Detail{Label: "Messages", Value: "1"}), "x r: 1 failed message in this dead-letter queue"},
		{res("cfn-stack", "UPDATE_ROLLBACK_COMPLETE", model.HealthDown), "! r: last update was rolled back"},
		{res("cfn-stack", "CREATE_FAILED", model.HealthDown, model.Detail{Label: "Status Reason", Value: "no access"}), "x r: create failed: no access"},
		{res("ecs-service", "active", model.HealthOK), ""},
		{res("ecs-service", "1/3 running", model.HealthWarn), "! r: only 1/3 running tasks"},
		{res("event-rule", "enabled", model.HealthOK, model.Detail{Label: "Targets", Value: "0"}), "! r: rule has no targets"},
		{res("target-group", "2 unhealthy", model.HealthWarn), "! r: 2 targets are unhealthy"},
		// Often deliberate, so not problems.
		{res("ec2-instance", "stopped", model.HealthDown), ""},
		{res("rds-instance", "stopped", model.HealthDown), ""},
		{res("target-group", "no load balancer", model.HealthWarn), ""},
	} {
		if got := texts(resourceProblems(c.r)); got != c.want {
			t.Errorf("%s %q: got %q, want %q", c.r.Type, c.r.Status, got, c.want)
		}
	}
}

func TestBrokenLinksOnlyWhenSure(t *testing.T) {
	invokes := func(target string) model.Relation { return model.Relation{Kind: model.RelInvokes, Target: target} }
	api := model.Resource{ARN: "api", Name: "api", Type: "apigateway-rest", Relations: []model.Relation{
		invokes(lambdaPrefix + "alive:prod"),
		invokes(lambdaPrefix + "gone:prod"),
		invokes(lambdaPrefix + "${stageVariables.fn}"),
		invokes("arn:aws:lambda:eu-west-1:111111111111:function:other-region"),
		invokes("arn:aws:lambda:us-east-1:222222222222:function:other-account"),
		invokes("arn:aws:sqs:us-east-1:111111111111:queue"),
	}}
	rs := []model.Resource{api, function("alive")}
	p := &Provider{}
	if got := texts(p.KnownProblems(rs, true)); got != "x api: invokes function gone, which does not exist" {
		t.Errorf("got %q", got)
	}
	if got := texts(p.KnownProblems(rs, false)); got != "" {
		t.Errorf("an incomplete scan proves nothing, got %q", got)
	}
}

// fakeCW serves per-function sums and records what was asked for.
type fakeCW struct {
	sums    map[string]map[string]float64 // metric → function → sum
	alarms  []types.MetricAlarm
	err     error
	queried map[string]int // metric → how many were billed
}

func (f *fakeCW) DescribeAlarms(context.Context, *cloudwatch.DescribeAlarmsInput, ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return &cloudwatch.DescribeAlarmsOutput{MetricAlarms: f.alarms}, f.err
}

func (f *fakeCW) ListMetrics(_ context.Context, in *cloudwatch.ListMetricsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.ListMetricsOutput, error) {
	out := &cloudwatch.ListMetricsOutput{}
	for fn := range f.sums[awssdk.ToString(in.MetricName)] {
		dim := types.Dimension{Name: awssdk.String("FunctionName"), Value: awssdk.String(fn)}
		alias := types.Dimension{Name: awssdk.String("Resource"), Value: awssdk.String(fn + ":live")}
		out.Metrics = append(out.Metrics,
			types.Metric{Dimensions: []types.Dimension{dim}},
			types.Metric{Dimensions: []types.Dimension{dim, alias}})
	}
	return out, f.err
}

func (f *fakeCW) GetMetricData(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	out := &cloudwatch.GetMetricDataOutput{}
	for _, q := range in.MetricDataQueries {
		metric := awssdk.ToString(q.MetricStat.Metric.MetricName)
		fn := awssdk.ToString(q.MetricStat.Metric.Dimensions[0].Value)
		f.queried[metric]++
		half := f.sums[metric][fn] / 2
		out.MetricDataResults = append(out.MetricDataResults, types.MetricDataResult{Id: q.Id, Values: []float64{half, half}})
	}
	return out, f.err
}

func TestLambdaErrorsAsksOnlyForWhatItNeeds(t *testing.T) {
	cw := &fakeCW{queried: map[string]int{}, sums: map[string]map[string]float64{
		"Errors":      {"bad": 38, "fine": 0, "rare": 2, "deleted": 5},
		"Throttles":   {"bad": 0, "fine": 1, "rare": 0},
		"Invocations": {"bad": 100, "rare": 10000},
	}}
	rs := []model.Resource{function("bad"), function("fine"), function("rare"), function("idle")}
	var d provider.Diagnosis
	diagnoseRegion(context.Background(), cw, "prod", "us-east-1", rs, time.Hour, provider.NewBudget(100), &d)

	model.SortProblems(d.Problems)
	want := "x bad: 38 errors (38% of invocations) in the last hour\n" +
		"x fine: throttled 1 time in the last hour\n" +
		"! rare: 2 errors (under 0.1% of invocations) in the last hour"
	if got := texts(d.Problems); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// idle published nothing and deleted is not scanned: neither is billed,
	// and invocations are read for the two failing functions only.
	if cw.queried["Errors"] != 3 || cw.queried["Throttles"] != 3 || cw.queried["Invocations"] != 2 || d.Metrics != 8 {
		t.Errorf("queried %v, reported %d", cw.queried, d.Metrics)
	}
	if len(d.Failures)+len(d.Notes) != 0 {
		t.Errorf("unexpected failures %v or notes %v", d.Failures, d.Notes)
	}
}

func TestLambdaErrorsStopsAtBudget(t *testing.T) {
	cw := &fakeCW{queried: map[string]int{}, sums: map[string]map[string]float64{
		"Errors": {"a": 1, "b": 1, "c": 1}, "Throttles": {"a": 0, "b": 0, "c": 0},
	}}
	rs := []model.Resource{function("a"), function("b"), function("c")}
	var d provider.Diagnosis
	diagnoseRegion(context.Background(), cw, "prod", "us-east-1", rs, time.Hour, provider.NewBudget(2), &d)
	if d.Metrics != 2 || cw.queried["Errors"] != 2 || cw.queried["Throttles"] != 0 {
		t.Errorf("queried %v, reported %d, want 2", cw.queried, d.Metrics)
	}
	if len(d.Notes) != 1 || len(d.Problems) != 2 {
		t.Errorf("want 2 problems and a note about the limit, got %v %v", d.Problems, d.Notes)
	}
}

func TestDiagnoseReportsWhatItCouldNotRead(t *testing.T) {
	cw := &fakeCW{err: errors.New("AccessDenied"), queried: map[string]int{}}
	var d provider.Diagnosis
	diagnoseRegion(context.Background(), cw, "prod", "us-east-1", []model.Resource{function("f")}, time.Hour, provider.NewBudget(9), &d)
	if len(d.Failures) != 2 {
		t.Errorf("alarms and metrics both failed, got %v", d.Failures)
	}
}

func TestFiringAlarms(t *testing.T) {
	alarm := func(name, dim, value string) types.MetricAlarm {
		return types.MetricAlarm{AlarmName: awssdk.String(name),
			Dimensions: []types.Dimension{{Name: awssdk.String(dim), Value: awssdk.String(value)}}}
	}
	cw := &fakeCW{alarms: []types.MetricAlarm{
		alarm("HighErrors", "FunctionName", "f"),
		alarm("Billing", "Currency", "USD"),
		alarm("TargetTracking-table/orders-AlarmLow-1", "TableName", "orders"),
	}}
	ps, err := firingAlarms(context.Background(), cw, "prod", "us-east-1", []model.Resource{function("f")})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := texts(ps), "x f: alarm HighErrors\nx Billing: alarm is firing"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if ps[0].Key != lambdaPrefix+"f" || ps[1].Key != "" {
		t.Errorf("only the function's alarm has a resource to open: %+v", ps)
	}
}
