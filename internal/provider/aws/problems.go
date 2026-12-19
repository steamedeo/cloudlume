package aws

import (
	"strings"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

var _ provider.Diagnoser = (*Provider)(nil)

// KnownProblems reads problems off scanned resources. States that are
// often deliberate are left out: stopped instances, target groups without
// a load balancer, disabled distributions. So are open security groups,
// which the entry points view covers.
func (p *Provider) KnownProblems(resources []model.Resource, complete bool) []model.Problem {
	var out []model.Problem
	for _, r := range resources {
		out = append(out, resourceProblems(r)...)
	}
	if complete {
		out = append(out, brokenLinks(resources)...)
	}
	return out
}

func resourceProblems(r model.Resource) []model.Problem {
	var out []model.Problem
	critical := func(text string) { out = append(out, model.NewProblem(r, model.SeverityCritical, text)) }
	warn := func(text string) { out = append(out, model.NewProblem(r, model.SeverityWarn, text)) }

	switch r.Type {
	case "lambda-function":
		if r.Health == model.HealthDown {
			critical("function is " + strings.ToLower(r.Status))
		}
		for _, rel := range r.Relations {
			if rel.Kind != model.RelTriggers {
				continue
			}
			source := lastSegment(streamOwner(rel.Target))
			switch {
			case strings.HasPrefix(rel.Via, mappingFailing):
				critical("trigger from " + source + " is failing: " + strings.TrimSuffix(strings.TrimPrefix(rel.Via, mappingFailing), ")"))
			case strings.HasPrefix(rel.Via, mappingVia+" (Disabled"):
				warn("trigger from " + source + " is disabled")
			}
		}

	case "sqs-queue":
		if strings.HasPrefix(r.Status, "DLQ:") {
			n := detailValue(r.Details, "Messages")
			critical(n + plural(n, " failed message", " failed messages") + " in this dead-letter queue")
		}

	case "sns-topic":
		if n := detailValue(r.Details, unconfirmedLabel); n != "" {
			warn(n + plural(n, " subscription was", " subscriptions were") + " never confirmed")
		}

	case "event-rule":
		switch {
		case r.Status == "disabled":
			warn("rule is disabled")
		case detailValue(r.Details, "Targets") == "0":
			warn("rule has no targets")
		}

	case "dynamodb-table":
		if r.Status == "INACCESSIBLE_ENCRYPTION_CREDENTIALS" {
			critical("table cannot use its encryption key")
		}

	case "cfn-stack":
		reason := detailValue(r.Details, "Status Reason")
		if reason != "" {
			reason = ": " + reason
		}
		switch {
		case strings.HasSuffix(r.Status, "_FAILED"), r.Status == "ROLLBACK_COMPLETE":
			critical(strings.ToLower(strings.ReplaceAll(r.Status, "_", " ")) + reason)
		case r.Status == "UPDATE_ROLLBACK_COMPLETE":
			warn("last update was rolled back" + reason)
		}

	case "ecs-service":
		switch {
		case r.Health == model.HealthDown:
			critical(r.Status)
		case strings.HasSuffix(r.Status, " running"):
			warn("only " + r.Status + " tasks")
		}

	case "target-group":
		switch {
		case r.Health == model.HealthDown:
			critical("all targets are unhealthy")
		case strings.HasSuffix(r.Status, " unhealthy"):
			n := strings.TrimSuffix(r.Status, " unhealthy")
			warn(n + plural(n, " target is", " targets are") + " unhealthy")
		case r.Status == "no targets":
			warn("load balancer has no targets to send traffic to")
		}

	case "load-balancer":
		switch r.Status {
		case "failed":
			critical("load balancer failed")
		case "active_impaired":
			warn("load balancer is impaired")
		}

	case "rds-instance", "elasticache-cluster":
		for _, bad := range []string{"failed", "incompatible", "storage-full", "inaccessible", "restore-error"} {
			if strings.Contains(r.Status, bad) {
				critical("status is " + r.Status)
				break
			}
		}
	}
	return out
}

// brokenLinks finds relations to a function or topic that does not exist.
// Only those two are checked: their listings are all-or-nothing, while
// other services skip single resources they cannot describe. The target's
// account and region must have others of its kind scanned, as proof that
// the listing covered them.
func brokenLinks(resources []model.Resource) []model.Problem {
	place := func(arn string) string {
		parts := strings.SplitN(arn, ":", 6)
		if len(parts) < 6 {
			return ""
		}
		switch {
		case parts[2] == "lambda" && strings.HasPrefix(parts[5], "function:"), parts[2] == "sns":
			return strings.Join(parts[:5], ":")
		}
		return ""
	}
	covered := map[string]bool{}
	for _, r := range resources {
		if r.Type == "lambda-function" || r.Type == "sns-topic" {
			covered[place(r.ARN)] = true
		}
	}

	g := model.BuildGraph(resources)
	var out []model.Problem
	for _, r := range resources {
		for _, l := range g.Outgoing(r.Key()) {
			p := place(l.Ref)
			// API Gateway stage variables are only known at request time.
			if l.Resource != nil || p == "" || !covered[p] || strings.Contains(l.Ref, "${") {
				continue
			}
			what := "function "
			if strings.Contains(p, ":sns:") {
				what = "topic "
			}
			name := lastSegment(unqualifiedFunctionARN(l.Ref))
			out = append(out, model.NewProblem(r, model.SeverityCritical,
				strings.ReplaceAll(string(l.Kind), "-", " ")+" "+what+name+", which does not exist"))
		}
	}
	return out
}

// streamOwner drops the stream part of a DynamoDB stream ARN, leaving the
// table.
func streamOwner(arn string) string {
	if i := strings.Index(arn, "/stream/"); i >= 0 {
		return arn[:i]
	}
	return arn
}

func plural(n, one, many string) string {
	if n == "1" {
		return one
	}
	return many
}
