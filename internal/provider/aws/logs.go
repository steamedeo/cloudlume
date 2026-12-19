package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

var _ provider.LogReader = (*Provider)(nil)

const (
	// errorPattern preselects messages on the server. It matches anywhere
	// in a message, so isErrorMessage then drops false hits.
	errorPattern = `?ERROR ?Error ?error ?Exception ?FATAL ?CRITICAL ?Traceback ?"timed out"`
	// These bound one search. Pages are often empty, because AWS returns
	// one for each stretch of log it has searched, matches or not: a quiet
	// function can need over ten for a day.
	maxLogPages  = 30
	maxLogEvents = 5000
	maxSampleLen = 8 << 10
	maxTitleLen  = 300

	// logGroupLabel is only set on functions that do not use the default
	// log group.
	logGroupLabel = "Log Group"
)

func defaultLogGroup(function string) string { return "/aws/lambda/" + function }

func (p *Provider) HasLogs(r model.Resource) bool { return r.Type == "lambda-function" }

func (p *Provider) ErrorLogs(ctx context.Context, account model.Account, r model.Resource, window time.Duration) (model.LogReport, error) {
	cfg, err := p.loadConfig(ctx, account.Name, r.Region)
	if err != nil {
		return model.LogReport{}, errors.New(errSummary(err))
	}
	report, err := functionErrors(ctx, cloudwatchlogs.NewFromConfig(cfg), r, window)
	var missing *types.ResourceNotFoundException
	if errors.As(err, &missing) {
		return report, provider.ErrNoLogs
	}
	if err != nil {
		return report, errors.New(errSummary(err))
	}
	return report, nil
}

// functionErrors uses the plain log search. AWS lists no charge for it,
// while Logs Insights is billed by the data it scans.
func functionErrors(ctx context.Context, client cloudwatchlogs.FilterLogEventsAPIClient, r model.Resource, window time.Duration) (model.LogReport, error) {
	group := detailValue(r.Details, logGroupLabel)
	shared := group != ""
	if !shared {
		group = defaultLogGroup(r.ID)
	}

	var report model.LogReport
	groups := map[string]*model.LogGroup{}
	s := logScan{client: client, group: group}
	now := time.Now()
	var newer time.Duration // age of the end of the stretch being read
	for _, age := range append(stretches(window), window) {
		end := now.Add(-newer)
		if newer > 0 {
			end = end.Add(-time.Millisecond) // both ends are included
		}
		events, done, err := s.read(ctx, now.Add(-age), end)
		if err != nil {
			return report, err
		}
		for _, e := range events {
			// In a log group several functions share, the stream names the
			// function: 2026/12/19/orders[$LATEST]0123…
			if shared && !strings.Contains(awssdk.ToString(e.LogStreamName), "/"+r.ID+"[") {
				continue
			}
			msg := cleanLog(awssdk.ToString(e.Message))
			if !isErrorMessage(msg) {
				continue
			}
			report.Errors++
			title := errorTitle(msg)
			at := time.UnixMilli(awssdk.ToInt64(e.Timestamp))
			key := fingerprint(title)
			g := groups[key]
			if g == nil {
				g = &model.LogGroup{}
				groups[key] = g
			}
			g.Count++
			if g.Count == 1 || at.After(g.Last) {
				g.Title, g.Sample, g.Last = title, sample(msg), at
			}
		}
		if !done {
			report.Partial = true
			if n := len(events); n > 0 {
				report.ReadBackTo = time.UnixMilli(awssdk.ToInt64(events[n-1].Timestamp))
			} else if newer > 0 {
				report.ReadBackTo = end
			}
			break
		}
		newer = age
	}

	for _, g := range groups {
		report.Groups = append(report.Groups, *g)
	}
	sort.Slice(report.Groups, func(i, j int) bool {
		a, b := report.Groups[i], report.Groups[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if !a.Last.Equal(b.Last) {
			return a.Last.After(b.Last)
		}
		return a.Title < b.Title
	})
	return report, nil
}

// stretches splits a long window into parts read one after the other,
// newest first, and returns the age at which each but the last starts.
// Pages without matches do not say how far the search got, so when it stops
// early the parts that were finished are all that is known to be read.
func stretches(window time.Duration) []time.Duration {
	var out []time.Duration
	for _, age := range []time.Duration{24 * time.Hour, 3 * 24 * time.Hour} {
		if age < window {
			out = append(out, age)
		}
	}
	return out
}

// logScan reads one log group within the limits of a single search.
type logScan struct {
	client        cloudwatchlogs.FilterLogEventsAPIClient
	group         string
	pages, events int
}

// read returns the matches between start and end, newest first, and
// whether that is all of them.
func (s *logScan) read(ctx context.Context, start, end time.Time) ([]types.FilteredLogEvent, bool, error) {
	p := cloudwatchlogs.NewFilterLogEventsPaginator(s.client, &cloudwatchlogs.FilterLogEventsInput{
		LogGroupName:  awssdk.String(s.group),
		FilterPattern: awssdk.String(errorPattern),
		StartTime:     awssdk.Int64(start.UnixMilli()),
		EndTime:       awssdk.Int64(end.UnixMilli()),
		StartFromHead: awssdk.Bool(false), // so the limits drop the oldest
	})
	var out []types.FilteredLogEvent
	for p.HasMorePages() {
		if s.pages >= maxLogPages || s.events >= maxLogEvents {
			return out, false, nil
		}
		page, err := p.NextPage(ctx)
		if err != nil {
			if s.pages > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return out, false, nil // what was read in time still counts
			}
			return out, false, err
		}
		s.pages++
		s.events += len(page.Events)
		out = append(out, page.Events...)
	}
	return out, true, nil
}

var (
	ansiRE = regexp.MustCompile("\x1b(\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)?|[@-_])")
	// prefixRE is what runtimes put before the message: time, request id
	// and level, in any order.
	prefixRE = regexp.MustCompile(`^(?:\s+|\[?\d{4}-\d\d-\d\d[T ][\d:.,]+(?:Z|[+-]\d\d:?\d\d)?\]?|(?:RequestId: )?[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}|\[?(?:ERROR|FATAL|CRITICAL)\]?:?\s)+`)
	// quietRE marks messages logged below the error level.
	quietRE = regexp.MustCompile(`(?:^|[\t\[ ])(?:TRACE|DEBUG|INFO|WARN|WARNING)(?:[\t\] :]|$)`)
	errorRE = regexp.MustCompile(`\b(?:ERROR|FATAL|CRITICAL)\b|(?:\b|[a-z])(?:Error|Exception)\b|^Traceback|timed out|(?i:^error\b|\berror:)`)

	errorFieldRE = regexp.MustCompile(`^\s*['"]?(?:err|error|exception|cause|errorMessage|message)['"]?:\s*([^\s{\[].*?),?$`)

	uuidRE   = regexp.MustCompile(`[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}`)
	hexRE    = regexp.MustCompile(`\b(?:0x)?[0-9a-fA-F]*\d[0-9a-fA-F]{7,}\b`)
	numberRE = regexp.MustCompile(`\d+`)
)

// cleanLog makes a message safe to print: whatever an application logs,
// it must not be able to move the cursor or restyle the terminal.
func cleanLog(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = ansiRE.ReplaceAllString(s, "")
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	s = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// isErrorMessage reports whether a message is an error rather than one
// that merely mentions the word.
func isErrorMessage(msg string) bool {
	if doc := jsonObject(msg); doc != nil {
		switch level := firstOf(doc, "level", "severity", "levelname", "log_level", "logLevel").(type) {
		case string:
			switch strings.ToLower(level) {
			case "error", "fatal", "critical", "alert", "emergency", "panic":
				return true
			}
			return false
		case float64: // pino and bunyan: 50 is error, 60 fatal
			return level >= 50
		}
		return jsonError(doc) != ""
	}
	for _, p := range []string{"START ", "END ", "REPORT ", "INIT_START "} {
		if strings.HasPrefix(msg, p) {
			return false
		}
	}
	first, _, _ := strings.Cut(msg, "\n")
	// The level comes before the message, so only look near the start.
	if quietRE.MatchString(first[:min(len(first), 100)]) {
		return false
	}
	return errorRE.MatchString(prefixRE.ReplaceAllString(msg, "")) || errorRE.MatchString(first)
}

// errorTitle reduces a message to one line saying what went wrong.
func errorTitle(msg string) string {
	body := msg
	if rest := prefixRE.ReplaceAllString(msg, ""); rest != "" {
		body = rest
	}
	title := ""
	// Node.js logs "Invoke Error <tab> {json}": the JSON says more.
	if i := strings.Index(body, "{"); i >= 0 {
		if doc := jsonObject(body[i:]); doc != nil {
			title = jsonError(doc)
			if title == "" {
				title, _ = firstOf(doc, "message", "msg").(string)
			}
		}
	}
	if title == "" {
		lines := strings.Split(body, "\n")
		title = lines[0]
		// A bare Python traceback names the error on its last line.
		if strings.HasPrefix(title, "Traceback") {
			title = lines[len(lines)-1]
		}
		// Node.js prints a logged object over several lines, which starts
		// with a bare bracket and is not JSON.
		if t := strings.TrimSpace(title); t == "{" || t == "[" {
			title = inspectedError(lines)
		}
	}
	title = strings.Join(strings.Fields(title), " ")
	if r := []rune(title); len(r) > maxTitleLen {
		title = string(r[:maxTitleLen]) + "…"
	}
	return title
}

// inspectedError finds the line that says what went wrong in an object
// printed by Node.js: its error field, or else the first line naming an
// error, or else its first field.
func inspectedError(lines []string) string {
	for _, l := range lines[1:] {
		if m := errorFieldRE.FindStringSubmatch(l); m != nil {
			return m[1]
		}
	}
	for _, l := range lines[1:] {
		if errorRE.MatchString(l) {
			return l
		}
	}
	return strings.Join(lines[:min(2, len(lines))], " ")
}

// fingerprint is the same for messages that differ only in ids, addresses
// and numbers.
func fingerprint(title string) string {
	title = uuidRE.ReplaceAllString(title, "#")
	title = hexRE.ReplaceAllString(title, "#")
	return numberRE.ReplaceAllString(title, "#")
}

// sample is the full message for display, with JSON laid out.
func sample(msg string) string {
	if jsonObject(msg) != nil {
		var b bytes.Buffer
		if json.Indent(&b, []byte(msg), "", "  ") == nil {
			msg = b.String()
		}
	}
	if len(msg) > maxSampleLen {
		msg = strings.ToValidUTF8(msg[:maxSampleLen], "") + "\n… (cut)"
	}
	return msg
}

func jsonObject(s string) map[string]any {
	if !strings.HasPrefix(s, "{") {
		return nil
	}
	var doc map[string]any
	if json.Unmarshal([]byte(s), &doc) != nil {
		return nil
	}
	return doc
}

// jsonError reads "type: message" out of a structured log entry, from its
// own fields or a nested error, or returns "".
func jsonError(doc map[string]any) string {
	for _, d := range []any{doc, doc["message"], firstOf(doc, "error", "err", "exception")} {
		switch v := d.(type) {
		case string:
			if _, isMessage := doc["message"].(string); !isMessage || v != doc["message"] {
				return v
			}
		case map[string]any:
			typ, _ := firstOf(v, "errorType", "type", "name").(string)
			text, _ := firstOf(v, "errorMessage", "message").(string)
			nested := v["errorType"] != nil || v["errorMessage"] != nil || v["stack"] != nil || v["stackTrace"] != nil
			if !nested {
				continue
			}
			switch {
			case typ != "" && text != "":
				return typ + ": " + text
			case typ != "" || text != "":
				return typ + text
			}
		}
	}
	return ""
}

func firstOf(doc map[string]any, keys ...string) any {
	for _, k := range keys {
		if v := doc[k]; v != nil {
			return v
		}
	}
	return nil
}
