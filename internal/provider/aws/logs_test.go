package aws

import (
	"context"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"

	"github.com/steamedeo/cloudlume/internal/model"
)

const reqID = "0f8fad5b-d9cb-469f-a165-70867728950e"

func TestErrorMessages(t *testing.T) {
	// want is the title, or "" for a message that is not an error.
	for _, c := range []struct{ msg, want string }{
		{"2026-12-19T20:00:00.123Z\t" + reqID + "\tERROR\tInvoke Error\t{\"errorType\":\"TypeError\",\"errorMessage\":\"x is undefined\",\"stack\":[]}", "TypeError: x is undefined"},
		{"2026-12-19T20:00:00.123Z\t" + reqID + "\tERROR\tpayment refused", "payment refused"},
		{"2026-12-19T20:00:00.123Z " + reqID + " Task timed out after 3.00 seconds", "Task timed out after 3.00 seconds"},
		{"[ERROR] ValueError: bad id\rTraceback (most recent call last):\r  File \"a.py\"", "ValueError: bad id"},
		{"Traceback (most recent call last):\n  File \"a.py\", line 1\nKeyError: 'id'", "KeyError: 'id'"},
		{"java.lang.RuntimeException: boom\n\tat a.b(C.java:1)", "java.lang.RuntimeException: boom"},
		{"RequestId: " + reqID + " Error: Runtime exited with error: signal: killed", "Error: Runtime exited with error: signal: killed"},
		{`{"level":"error","msg":"boom"}`, "boom"},
		{`{"level":50,"msg":"boom"}`, "boom"},
		{`{"level":"ERROR","message":{"errorType":"E","errorMessage":"nested"}}`, "E: nested"},
		{`{"level":"ERROR","message":"save failed","error":"disk full"}`, "disk full"},
		{"error: cannot connect", "error: cannot connect"},
		{"2026-12-19T20:00:00.123Z\t" + reqID + "\tERROR\t{\n  err: DatabaseError: pool is closed\n      at run (file:///var/task/db.mjs:1:2) {\n    '$fault': 'client'\n  }\n} Database error", "DatabaseError: pool is closed"},
		{"2026-12-19T20:00:00.123Z\t" + reqID + "\tERROR\t{\n  id: 4,\n  message: 'not found',\n}", "'not found'"},
		{"2026-12-19T20:00:00.123Z\t" + reqID + "\tERROR\t{\n  id: 4\n}", "{ id: 4"},
		// These only mention errors.
		{`{"level":"info","message":"0 errors","error":null}`, ""},
		{`{"level":30,"msg":"Error count is 0"}`, ""},
		{`{"message":"ok","error":null}`, ""},
		{"2026-12-19T20:00:00.123Z\t" + reqID + "\tINFO\tErrors so far: 0, last Error: none", ""},
		{"[WARNING] retrying after Error: busy", ""},
		{"processed 10 items with 0 errors", ""},
		{"REPORT RequestId: " + reqID + " Status: error Error Type: Runtime.ExitError", ""},
	} {
		msg := cleanLog(c.msg)
		got := ""
		if isErrorMessage(msg) {
			got = errorTitle(msg)
		}
		if got != c.want {
			t.Errorf("%q\n got %q\nwant %q", c.msg, got, c.want)
		}
	}
}

func TestCleanLogRemovesTerminalControl(t *testing.T) {
	in := "\x1b[31mred\x1b[0m \x1b]0;title\x07ok\x1b[2J\x08\u202eevil\r\nnext\x00"
	if got, want := cleanLog(in), "red okevil\nnext"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// fakeLogs serves one event per page.
type fakeLogs struct {
	events []types.FilteredLogEvent
	inputs []*cloudwatchlogs.FilterLogEventsInput
}

func (f *fakeLogs) FilterLogEvents(_ context.Context, in *cloudwatchlogs.FilterLogEventsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.FilterLogEventsOutput, error) {
	i := len(f.inputs)
	f.inputs = append(f.inputs, in)
	out := &cloudwatchlogs.FilterLogEventsOutput{}
	if i < len(f.events) {
		out.Events = f.events[i : i+1]
	}
	if i+1 < len(f.events) {
		out.NextToken = awssdk.String(strings.Repeat("t", i+1))
	}
	return out, nil
}

func logEvent(stream, msg string, at int64) types.FilteredLogEvent {
	return types.FilteredLogEvent{LogStreamName: awssdk.String(stream), Message: awssdk.String(msg), Timestamp: awssdk.Int64(at)}
}

func TestFunctionErrorsGroupsRepeats(t *testing.T) {
	f := &fakeLogs{events: []types.FilteredLogEvent{
		logEvent("s", "ERROR order 43 not found", 3000),
		logEvent("s", "ERROR disk full", 2500),
		logEvent("s", "ERROR order 42 not found", 2000),
	}}
	got, err := functionErrors(context.Background(), f, function("orders"), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if got.Errors != 3 || len(got.Groups) != 2 || got.Partial {
		t.Fatalf("report = %+v", got)
	}
	if g := got.Groups[0]; g.Count != 2 || g.Title != "order 43 not found" || g.Last.UnixMilli() != 3000 {
		t.Errorf("the repeated error should come first with its latest message, got %+v", g)
	}
	in := f.inputs[0]
	if awssdk.ToString(in.LogGroupName) != "/aws/lambda/orders" || awssdk.ToBool(in.StartFromHead) {
		t.Errorf("should read the function's own log group, newest first: %+v", in)
	}
}

func TestFunctionErrorsStopsAtLimit(t *testing.T) {
	f := &fakeLogs{}
	for range maxLogPages + 3 {
		f.events = append(f.events, logEvent("s", "ERROR boom", 1))
	}
	got, _ := functionErrors(context.Background(), f, function("orders"), time.Hour)
	if len(f.inputs) != maxLogPages || !got.Partial {
		t.Errorf("made %d calls, partial = %v", len(f.inputs), got.Partial)
	}
}

func TestFunctionErrorsInSharedLogGroup(t *testing.T) {
	f := &fakeLogs{events: []types.FilteredLogEvent{
		logEvent("2026/12/19/orders[$LATEST]ab", "ERROR mine", 1),
		logEvent("2026/12/19/other-orders[$LATEST]cd", "ERROR not mine", 1),
	}}
	r := function("orders")
	r.Details = []model.Detail{{Label: logGroupLabel, Value: "/shared"}}
	got, _ := functionErrors(context.Background(), f, r, time.Hour)
	if awssdk.ToString(f.inputs[0].LogGroupName) != "/shared" || got.Errors != 1 || got.Groups[0].Title != "mine" {
		t.Errorf("report = %+v", got)
	}
}

// bigPages always has another full page.
type bigPages struct{ calls int }

func (f *bigPages) FilterLogEvents(context.Context, *cloudwatchlogs.FilterLogEventsInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.FilterLogEventsOutput, error) {
	f.calls++
	events := make([]types.FilteredLogEvent, maxLogEvents/2)
	for i := range events {
		events[i] = logEvent("s", "ERROR boom", 1)
	}
	return &cloudwatchlogs.FilterLogEventsOutput{Events: events, NextToken: awssdk.String(strings.Repeat("t", f.calls))}, nil
}

func TestFunctionErrorsStopsAtEventLimit(t *testing.T) {
	f := &bigPages{}
	got, _ := functionErrors(context.Background(), f, function("orders"), time.Hour)
	if f.calls != 2 || !got.Partial || got.Errors != maxLogEvents {
		t.Errorf("made %d calls, partial = %v, errors = %d", f.calls, got.Partial, got.Errors)
	}
}

func TestLongWindowSaysHowFarItRead(t *testing.T) {
	// The first day needs two pages; the two days before never finish.
	f := &emptyPages{unfinished: 2}
	got, err := functionErrors(context.Background(), f, function("orders"), 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if age := time.Since(got.ReadBackTo); !got.Partial || age < 24*time.Hour || age > 25*time.Hour || f.calls != maxLogPages {
		t.Errorf("partial = %v, read back %v after %d calls", got.Partial, age, f.calls)
	}

	f = &emptyPages{unfinished: 99}
	got, _ = functionErrors(context.Background(), f, function("orders"), 7*24*time.Hour)
	if got.Partial || f.stretch != 3 {
		t.Errorf("partial = %v after %d stretches, want all 3", got.Partial, f.stretch)
	}
	if want := 7 * 24 * time.Hour; f.covered < want-time.Second || f.covered > want {
		t.Errorf("the stretches cover %v, want %v", f.covered, want)
	}
}

// emptyPages finds nothing: two pages for each stretch, except that the
// unfinished one goes on forever.
type emptyPages struct {
	unfinished, stretch, calls int
	covered                    time.Duration
}

func (f *emptyPages) FilterLogEvents(_ context.Context, in *cloudwatchlogs.FilterLogEventsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.FilterLogEventsOutput, error) {
	f.calls++
	if in.NextToken == nil {
		f.stretch++
		f.covered += time.Duration(awssdk.ToInt64(in.EndTime)-awssdk.ToInt64(in.StartTime)) * time.Millisecond
	}
	out := &cloudwatchlogs.FilterLogEventsOutput{}
	if in.NextToken == nil || f.stretch == f.unfinished {
		out.NextToken = awssdk.String(strings.Repeat("t", f.calls))
	}
	return out, nil
}
