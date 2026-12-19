package model

import (
	"fmt"
	"time"
)

// LogGroup is one distinct error in a resource's logs: messages that only
// differ in ids and numbers count as the same one.
type LogGroup struct {
	Title  string // one line: what went wrong
	Sample string // the latest full message
	Count  int
	Last   time.Time
}

// LogReport is what a resource logged as errors over a time window. It may
// hold sensitive data, so it is only ever shown, never stored.
type LogReport struct {
	Groups []LogGroup // most frequent first
	Errors int
	// Partial says that only the newest messages were read: back to
	// ReadBackTo, or an unknown time if that is zero.
	Partial    bool
	ReadBackTo time.Time
}

// Span names a time span of whole hours or days.
func Span(d time.Duration) string {
	n, unit := int(d.Hours()), "hour"
	if d > 24*time.Hour {
		n, unit = n/24, "day"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// LastSpan names the span ending now: "last hour", "last 7 days".
func LastSpan(d time.Duration) string {
	if d == time.Hour {
		return "last hour"
	}
	return "last " + Span(d)
}
