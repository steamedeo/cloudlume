package model

import (
	"reflect"
	"testing"
)

const (
	fnARN    = "arn:aws:lambda:us-east-1:111111111111:function:orders"
	queueARN = "arn:aws:sqs:us-east-1:111111111111:orders-queue"
	queueURL = "https://sqs.us-east-1.amazonaws.com/111111111111/orders-queue"
	tableARN = "arn:aws:dynamodb:us-east-1:111111111111:table/orders"
	tgARN    = "arn:aws:elasticloadbalancing:us-east-1:111111111111:targetgroup/web/abc"
	lbARN    = "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/web/123"
)

func graphFixture() []Resource {
	return []Resource{
		{ARN: fnARN, Name: "orders", Relations: []Relation{
			// Event source mappings are recorded on the function, pointing in.
			{Kind: RelTriggers, Target: queueARN, Via: "event source mapping", Incoming: true},
			// Streams resolve to their table.
			{Kind: RelTriggers, Target: tableARN + "/stream/2024-01-01T00:00:00.000", Incoming: true},
			{Kind: RelUsesRole, Target: "arn:aws:iam::111111111111:role/not-scanned"},
		}},
		{ARN: queueARN, Name: "orders-queue", Aliases: []string{queueURL}},
		{ARN: tableARN, Name: "orders", Aliases: []string{tableARN + "/stream/2024-01-01T00:00:00.000"}},
		{ARN: "arn:aws:apigateway:us-east-1::/restapis/abc", Name: "api", Relations: []Relation{
			// A qualified function ARN still means the function.
			{Kind: RelInvokes, Target: fnARN + ":live", Via: "POST /orders"},
			{Kind: RelInvokes, Target: queueURL, Via: "POST /enqueue"},
		}},
		{ARN: lbARN, Name: "web", Aliases: []string{"web-123.us-east-1.elb.amazonaws.com"}},
		{ARN: tgARN, Name: "web-tg", Relations: []Relation{{Kind: RelRoutesTo, Target: lbARN, Incoming: true}}},
		{Name: "www.example.com", Type: "dns-record", Relations: []Relation{
			{Kind: RelRoutesTo, Target: "dualstack.WEB-123.us-east-1.elb.amazonaws.com."},
		}},
	}
}

func kinds(ls []Link) []string {
	var out []string
	for _, l := range ls {
		name := l.Ref
		if l.Resource != nil {
			name = l.Resource.Name
		}
		out = append(out, string(l.Kind)+" "+name)
	}
	return out
}

func TestGraphResolvesRelationsBothWays(t *testing.T) {
	rs := graphFixture()
	g := BuildGraph(rs)

	if got, want := kinds(g.Incoming(fnARN)), []string{
		"invokes api", "triggers orders", "triggers orders-queue",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("function incoming = %v, want %v", got, want)
	}
	if got, want := kinds(g.Outgoing(fnARN)), []string{
		"uses-role arn:aws:iam::111111111111:role/not-scanned",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("function outgoing = %v, want %v", got, want)
	}
	if out := g.Outgoing(fnARN); out[0].Resource != nil {
		t.Fatal("a relation to a resource that was not scanned must stay unresolved")
	}

	// The queue resolves by URL as well as ARN.
	if got, want := kinds(g.Outgoing(queueARN)), []string{"triggers orders"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("queue outgoing = %v, want %v", got, want)
	}
	if got := kinds(g.Incoming(queueARN)); !reflect.DeepEqual(got, []string{"invokes api"}) {
		t.Fatalf("queue incoming = %v, want the API that enqueues by URL", got)
	}

	// An incoming relation found on the target group shows as the load
	// balancer's outgoing link.
	if got := kinds(g.Outgoing(lbARN)); !reflect.DeepEqual(got, []string{"routes-to web-tg"}) {
		t.Fatalf("load balancer outgoing = %v", got)
	}
	// DNS targets match case-insensitively, without the trailing dot.
	if got := kinds(g.Incoming(lbARN)); !reflect.DeepEqual(got, []string{"routes-to www.example.com"}) {
		t.Fatalf("load balancer incoming = %v, want the DNS record", got)
	}
}

func TestGraphDeduplicatesRepeatedRelations(t *testing.T) {
	rs := []Resource{
		{ARN: fnARN, Name: "fn"},
		{ARN: "arn:aws:apigateway:us-east-1::/restapis/abc", Name: "api", Relations: []Relation{
			{Kind: RelInvokes, Target: fnARN, Via: "GET /a"},
			{Kind: RelInvokes, Target: fnARN, Via: "GET /b"},
		}},
	}
	g := BuildGraph(rs)
	if n := len(g.Incoming(fnARN)); n != 1 {
		t.Fatalf("two routes to one function should show as one link, got %d", n)
	}
}

func TestNormalizeRef(t *testing.T) {
	cases := map[string]string{
		fnARN + ":prod": fnARN,
		"arn:aws:elasticloadbalancing:us-east-1:1:listener/app/web/123/456": "arn:aws:elasticloadbalancing:us-east-1:1:loadbalancer/app/web/123",
		"https://Api.Example.com/v1/orders?x=1":                             "api.example.com",
		"db.example.com:5432":                                               "db.example.com",
		"Example.com.":                                                      "example.com",
		"10.0.1.5":                                                          "10.0.1.5",
		queueURL + "/":                                                      queueURL,
	}
	for in, want := range cases {
		if got := normalizeRef(in); got != want {
			t.Errorf("normalizeRef(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDiffResources(t *testing.T) {
	before := []Resource{
		{ARN: "a", Name: "kept", Status: "ok", Details: []Detail{{Label: "Item Count", Value: "1"}}},
		{ARN: "b", Name: "changed", Status: "running", Tags: map[string]string{"env": "dev"}},
		{ARN: "c", Name: "gone"},
	}
	after := []Resource{
		// Only a volatile counter changed: not reported.
		{ARN: "a", Name: "kept", Status: "ok", Details: []Detail{{Label: "Item Count", Value: "99"}}},
		{ARN: "b", Name: "changed", Status: "stopped", Tags: map[string]string{"env": "prod"}, Exposure: "public IP 1.2.3.4"},
		{ARN: "d", Name: "new"},
	}
	added, removed, changed := DiffResources(before, after)
	if len(added) != 1 || added[0].Name != "new" {
		t.Fatalf("added = %v", added)
	}
	if len(removed) != 1 || removed[0].Name != "gone" {
		t.Fatalf("removed = %v", removed)
	}
	if len(changed) != 1 || !reflect.DeepEqual(changed[0].Fields, []string{"Status", "Exposure", "Tags"}) {
		t.Fatalf("changed = %+v, want one change to Status, Exposure and Tags", changed)
	}
}

func TestPartialError(t *testing.T) {
	var err error = &PartialError{Failures: []string{"sqs (us-east-1): AccessDenied"}}
	if !IsPartial(err) {
		t.Fatal("IsPartial should recognize a *PartialError")
	}
	if IsPartial(nil) {
		t.Fatal("nil is not a partial error")
	}
}

func TestGraphManualEdges(t *testing.T) {
	noARN := Resource{Provider: "aws", Account: "prod", Region: "global", Type: "dns-record", ID: "A/x", Name: "x"}
	rs := []Resource{
		{ARN: "arn:aws:lambda:us-east-1:1:function:f", Name: "f", Relations: []Relation{{Kind: RelInvokes, Target: "arn:aws:lambda:us-east-1:1:function:g"}}},
		{ARN: "arn:aws:lambda:us-east-1:1:function:g", Name: "g"},
		noARN,
	}
	f, h := rs[0].ARN, rs[1].ARN
	toRecord := Edge{From: f, Kind: RelUnclassified, To: noARN.Key()}
	gone := Edge{From: "arn:aws:dynamodb:us-east-1:1:table/gone", Kind: RelReads, To: f}
	g := BuildGraph(rs, Edge{From: f, Kind: RelInvokes, To: h}, toRecord, gone)

	out := g.Outgoing(f)
	if len(out) != 2 {
		t.Fatalf("a manual edge that is also detected should show once, got %+v", out)
	}
	if out[0].Kind != RelInvokes || out[0].Manual != nil {
		t.Errorf("the detected relation should win, got %+v", out[0])
	}
	if out[1].Manual == nil || *out[1].Manual != toRecord || out[1].Resource == nil {
		t.Errorf("a target without an ARN should resolve by key, got %+v", out[1])
	}
	if in := g.Incoming(noARN.Key()); len(in) != 1 || in[0].Resource == nil || in[0].Resource.Name != "f" {
		t.Errorf("the other end should list it too, got %+v", in)
	}
	if in := g.Incoming(f); len(in) != 1 || in[0].Resource != nil || in[0].Ref != gone.From {
		t.Errorf("an end that is not scanned should stay listed by its key, got %+v", in)
	}
}
