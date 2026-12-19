package provider

import (
	"context"
	"time"

	"github.com/steamedeo/cloudlume/internal/model"
)

// LogReader is optionally implemented by providers that can read what a
// resource logged.
type LogReader interface {
	// HasLogs reports whether ErrorLogs works for r. It makes no API calls.
	HasLogs(r model.Resource) bool

	// ErrorLogs returns the errors r logged in the last window, newest
	// first up to a fixed limit. It is only called when the user asks.
	ErrorLogs(ctx context.Context, account model.Account, r model.Resource, window time.Duration) (model.LogReport, error)
}

// LogReaderFor returns the log reader that covers r, or nil.
func LogReaderFor(ps []Provider, r model.Resource) LogReader {
	for _, p := range ps {
		if l, ok := p.(LogReader); ok && p.Name() == r.Provider && l.HasLogs(r) {
			return l
		}
	}
	return nil
}
