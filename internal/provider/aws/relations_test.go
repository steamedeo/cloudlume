package aws

import (
	"reflect"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

func testScope() scope {
	return scope{accountID: "111111111111", region: "us-east-1", partition: "aws"}
}

func TestAddIntegration(t *testing.T) {
	s := testScope()
	cases := []struct {
		uri  string
		want model.Relation
	}{
		{
			"arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/arn:aws:lambda:us-east-1:111111111111:function:orders/invocations",
			model.Relation{Kind: model.RelInvokes, Target: "arn:aws:lambda:us-east-1:111111111111:function:orders", Via: "GET /"},
		},
		{
			"arn:aws:apigateway:us-east-1:sqs:path/111111111111/orders-queue",
			model.Relation{Kind: model.RelInvokes, Target: "arn:aws:sqs:us-east-1:111111111111:orders-queue", Via: "GET /"},
		},
		{
			"https://backend.example.com/{proxy}",
			model.Relation{Kind: model.RelRoutesTo, Target: "https://backend.example.com/{proxy}", Via: "GET /"},
		},
	}
	for _, c := range cases {
		var rs []model.Relation
		addIntegration(s, &rs, c.uri, "GET /")
		if len(rs) != 1 || rs[0] != c.want {
			t.Errorf("addIntegration(%q) = %+v, want %+v", c.uri, rs, c.want)
		}
	}
}

func TestDefinitionTargets(t *testing.T) {
	def := `{
		"StartAt": "Charge",
		"States": {
			"Charge": {"Type": "Task", "Resource": "arn:aws:lambda:us-east-1:111111111111:function:charge", "Next": "Notify"},
			"Notify": {"Type": "Task", "Resource": "arn:aws:states:::sns:publish",
				"Parameters": {"TopicArn": "arn:aws:sns:us-east-1:111111111111:orders", "Message.$": "$"}, "Next": "Queue"},
			"Queue": {"Type": "Task", "Resource": "arn:aws:states:::sqs:sendMessage",
				"Parameters": {"QueueUrl": "https://sqs.us-east-1.amazonaws.com/111111111111/q"}, "End": true}
		}
	}`
	got := definitionTargets(testScope(), def)
	want := []string{
		"arn:aws:lambda:us-east-1:111111111111:function:charge",
		"arn:aws:sns:us-east-1:111111111111:orders",
		"https://sqs.us-east-1.amazonaws.com/111111111111/q",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("definitionTargets = %v, want %v", got, want)
	}
}

func TestTrustedPrincipals(t *testing.T) {
	doc := "%7B%22Version%22%3A%222012-10-17%22%2C%22Statement%22%3A%5B%7B%22Effect%22%3A%22Allow%22%2C" +
		"%22Principal%22%3A%7B%22Service%22%3A%5B%22lambda.amazonaws.com%22%2C%22edgelambda.amazonaws.com%22%5D%2C" +
		"%22AWS%22%3A%22arn%3Aaws%3Aiam%3A%3A222222222222%3Aroot%22%7D%2C%22Action%22%3A%22sts%3AAssumeRole%22%7D%5D%7D"
	got := trustedPrincipals(doc)
	want := []string{"arn:aws:iam::222222222222:root", "edgelambda.amazonaws.com", "lambda.amazonaws.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("trustedPrincipals = %v, want %v", got, want)
	}
}

func TestUnqualifiedFunctionARN(t *testing.T) {
	base := "arn:aws:lambda:us-east-1:111111111111:function:orders"
	for _, in := range []string{base, base + ":live", base + ":42"} {
		if got := unqualifiedFunctionARN(in); got != base {
			t.Errorf("unqualifiedFunctionARN(%q) = %q", in, got)
		}
	}
}

func TestApplyTargetHealth(t *testing.T) {
	s := testScope()
	r := model.Resource{Status: "attached", Health: model.HealthOK}
	th := func(id string, state elbtypes.TargetHealthStateEnum) elbtypes.TargetHealthDescription {
		return elbtypes.TargetHealthDescription{
			Target:       &elbtypes.TargetDescription{Id: awssdk.String(id), Port: awssdk.Int32(80)},
			TargetHealth: &elbtypes.TargetHealth{State: state},
		}
	}
	applyTargetHealth(s, &r, elbtypes.TargetTypeEnumInstance, []elbtypes.TargetHealthDescription{
		th("i-1", elbtypes.TargetHealthStateEnumHealthy),
		th("i-2", elbtypes.TargetHealthStateEnumUnhealthy),
	})
	if r.Health != model.HealthWarn || r.Status != "1 unhealthy" {
		t.Fatalf("status = %q/%s, want a warning for one unhealthy target", r.Status, r.Health)
	}
	if len(r.Relations) != 2 || r.Relations[0].Target != "arn:aws:ec2:us-east-1:111111111111:instance/i-1" {
		t.Fatalf("instance targets should link by instance ARN, got %+v", r.Relations)
	}
}

func TestApplyTagsPromotesNameTag(t *testing.T) {
	rs := []model.Resource{
		{ARN: "arn:a", ID: "vpc-1", Name: "vpc-1"},
		{ARN: "arn:b", ID: "fn", Name: "fn", Tags: map[string]string{"app": "own"}},
	}
	applyTags(rs, map[string]map[string]string{
		"arn:a": {"Name": "main"},
		"arn:b": {"app": "from-tagging", "team": "x"},
	})
	if rs[0].Name != "main" {
		t.Fatalf("a Name tag should replace an id-only name, got %q", rs[0].Name)
	}
	if rs[1].Tags["app"] != "own" || rs[1].Tags["team"] != "x" {
		t.Fatalf("tags from the listing call win, the rest are merged: %v", rs[1].Tags)
	}
}

func TestStackHealth(t *testing.T) {
	cases := map[string]model.Health{
		"CREATE_COMPLETE":          model.HealthOK,
		"UPDATE_IN_PROGRESS":       model.HealthWarn,
		"UPDATE_ROLLBACK_COMPLETE": model.HealthDown,
		"CREATE_FAILED":            model.HealthDown,
	}
	for status, want := range cases {
		if got := stackHealth(status); got != want {
			t.Errorf("stackHealth(%s) = %s, want %s", status, got, want)
		}
	}
}

func TestSecurityGroupExposureListsOpenPorts(t *testing.T) {
	g := ec2types.SecurityGroup{
		GroupId: awssdk.String("sg-1"),
		IpPermissions: []ec2types.IpPermission{
			{IpProtocol: awssdk.String("tcp"), FromPort: awssdk.Int32(443), ToPort: awssdk.Int32(443),
				IpRanges: []ec2types.IpRange{{CidrIp: awssdk.String("0.0.0.0/0")}}},
			{IpProtocol: awssdk.String("tcp"), FromPort: awssdk.Int32(22), ToPort: awssdk.Int32(22),
				IpRanges: []ec2types.IpRange{{CidrIp: awssdk.String("10.0.0.0/8")}}},
			{IpProtocol: awssdk.String("-1"),
				Ipv6Ranges: []ec2types.Ipv6Range{{CidrIpv6: awssdk.String("::/0")}}},
		},
	}
	r := securityGroupToResource(testScope(), g)
	if want := "inbound open to the internet: tcp/443, all traffic"; r.Exposure != want {
		t.Fatalf("exposure = %q, want %q (the private 10/8 rule must not count)", r.Exposure, want)
	}
}

func TestSummarizeFailures(t *testing.T) {
	var fs []failure
	// A region that rejects the credentials on every service.
	for _, svc := range []string{"ec2", "lambda", "sqs", "rds"} {
		fs = append(fs, failure{service: svc, region: "eu-south-1", code: "UnrecognizedClientException", summary: "x"})
	}
	// The same permission gap on several services.
	for _, svc := range []string{"apigateway", "ecs", "kinesis"} {
		fs = append(fs, failure{service: svc, region: "us-east-1", code: "AccessDeniedException", summary: "x"})
	}
	// A one-off.
	fs = append(fs, failure{service: "lambda", region: "us-east-1", code: "TooManyRequestsException", summary: "TooManyRequestsException: Rate exceeded"})

	got := summarizeFailures(fs)
	want := []string{
		"AccessDeniedException on 3 services: the profile needs read-only permissions (for example the ReadOnlyAccess managed policy): apigateway (us-east-1), ecs (us-east-1), kinesis (us-east-1)",
		"eu-south-1: every call rejected the credentials (UnrecognizedClientException); the region is probably not enabled for this account",
		"lambda (us-east-1): TooManyRequestsException: Rate exceeded",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("summarizeFailures =\n%q\nwant\n%q", got, want)
	}
}

func TestHomeRegion(t *testing.T) {
	if got := homeRegion([]string{"eu-south-1", "eu-west-1"}); got != "us-east-1" {
		t.Fatalf("commercial accounts should resolve identity in us-east-1, got %s", got)
	}
	if got := homeRegion([]string{"cn-north-1"}); got != "cn-north-1" {
		t.Fatalf("other partitions should use their first region, got %s", got)
	}
}
