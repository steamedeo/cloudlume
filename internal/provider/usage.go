package provider

// CallRecorder counts the API calls providers make. It must be safe for
// concurrent use.
type CallRecorder interface {
	// RecordCalls counts requests sent, retries included, and billable
	// metrics requested.
	RecordCalls(provider, account, service string, calls, metrics int)
}

// Metered is optionally implemented by providers that report their calls.
type Metered interface {
	SetRecorder(r CallRecorder)
}

// ApplyRecorder makes every metered provider among ps report to r.
func ApplyRecorder(ps []Provider, r CallRecorder) {
	for _, p := range ps {
		if m, ok := p.(Metered); ok {
			m.SetRecorder(r)
		}
	}
}
