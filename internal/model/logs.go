package model

import "time"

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
	// Partial says that only the newest messages were read.
	Partial bool
}
