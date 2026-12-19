// Package usage counts the API calls cloudlume makes, per day. It does not
// know who makes them (providers report to a Meter) or how counts are
// stored: Repository is implemented by internal/store.
package usage

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"
)

// Record is what was used of one service through one account in a day.
type Record struct {
	Day      string // local date, 2006-01-02
	Provider string
	Account  string
	Service  string

	Calls   int // requests sent, retries included
	Metrics int // billable metrics requested
}

// Repository keeps the counts of every day.
type Repository interface {
	// Add adds the counts in records to what is already stored.
	Add(ctx context.Context, records []Record) error
	// Since returns the counts of day and every later one.
	Since(ctx context.Context, day string) ([]Record, error)
}

// KeepDays is how many days of counts are kept.
const KeepDays = 90

type key struct{ day, provider, account, service string }

type count struct{ calls, metrics int }

// Meter counts calls in memory until Flush saves them. It is safe for
// concurrent use.
type Meter struct {
	repo Repository
	now  func() time.Time

	flushing sync.Mutex // one Flush at a time

	mu      sync.Mutex
	saved   map[key]count // what the repository held at the last Flush
	unsaved map[key]count
	err     error
}

// NewMeter returns a meter saving to repo. With a nil repo it only counts
// for as long as it lives.
func NewMeter(repo Repository) *Meter {
	return &Meter{repo: repo, now: time.Now, saved: map[key]count{}, unsaved: map[key]count{}}
}

func (m *Meter) today() string { return m.now().Format(time.DateOnly) }

// RecordCalls counts requests and billable metrics.
func (m *Meter) RecordCalls(provider, account, service string, calls, metrics int) {
	k := key{m.today(), provider, account, service}
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.unsaved[k]
	m.unsaved[k] = count{c.calls + calls, c.metrics + metrics}
}

// Flush saves what was counted since the last time, and picks up what
// other running copies saved today.
func (m *Meter) Flush(ctx context.Context) error {
	if m.repo == nil {
		return nil
	}
	m.flushing.Lock()
	defer m.flushing.Unlock()

	err := m.flush(ctx)
	m.mu.Lock()
	m.err = err
	m.mu.Unlock()
	return err
}

func (m *Meter) flush(ctx context.Context) error {
	m.mu.Lock()
	batch := make(map[key]count, len(m.unsaved))
	var records []Record
	for k, c := range m.unsaved {
		batch[k] = c
		records = append(records, Record{k.day, k.provider, k.account, k.service, c.calls, c.metrics})
	}
	m.mu.Unlock()

	if len(records) > 0 {
		if err := m.repo.Add(ctx, records); err != nil {
			return err // still counted as unsaved
		}
		m.mu.Lock()
		for k, c := range batch {
			s, u := m.saved[k], m.unsaved[k]
			m.saved[k] = count{s.calls + c.calls, s.metrics + c.metrics}
			if u == c {
				delete(m.unsaved, k)
			} else {
				m.unsaved[k] = count{u.calls - c.calls, u.metrics - c.metrics}
			}
		}
		m.mu.Unlock()
	}

	stored, err := m.repo.Since(ctx, m.today())
	if err != nil {
		return err
	}
	saved := counts(stored)
	m.mu.Lock()
	m.saved = saved
	m.mu.Unlock()
	return nil
}

func counts(records []Record) map[key]count {
	out := make(map[key]count, len(records))
	for _, r := range records {
		out[key{r.Day, r.Provider, r.Account, r.Service}] = count{r.Calls, r.Metrics}
	}
	return out
}

// Share is how many calls one account or service made.
type Share struct {
	Name  string
	Calls int
}

// Summary is the usage of one day.
type Summary struct {
	Day     string // local date, 2006-01-02
	Calls   int
	Metrics int
	// ByAccount and ByService are sorted, most calls first.
	ByAccount []Share
	ByService []Share
	// Err is why the last Flush failed, if it did.
	Err error
}

// Today sums everything counted today, saved or not.
func (m *Meter) Today() Summary {
	day := m.today()
	m.mu.Lock()
	defer m.mu.Unlock()

	s := summarize(day, m.saved, m.unsaved)
	s.Err = m.err
	return s
}

// History returns every day with calls among the last n, newest first.
// Today is always in it.
func (m *Meter) History(ctx context.Context, n int) ([]Summary, error) {
	today := m.Today()
	if m.repo == nil {
		return []Summary{today}, nil
	}
	if err := m.Flush(ctx); err != nil {
		return []Summary{today}, err
	}
	stored, err := m.repo.Since(ctx, m.now().AddDate(0, 0, 1-n).Format(time.DateOnly))
	if err != nil {
		return []Summary{today}, err
	}
	all := counts(stored)
	days := map[string]bool{}
	for k := range all {
		days[k.day] = true
	}
	today = m.Today()
	out := []Summary{today}
	for day := range days {
		if day != today.Day {
			out = append(out, summarize(day, all))
		}
	}
	slices.SortFunc(out, func(a, b Summary) int { return cmp.Compare(b.Day, a.Day) })
	return out, nil
}

func summarize(day string, sources ...map[key]count) Summary {
	s := Summary{Day: day}
	accounts, services := map[string]int{}, map[string]int{}
	for _, source := range sources {
		for k, c := range source {
			if k.day != day {
				continue
			}
			s.Calls += c.calls
			s.Metrics += c.metrics
			if c.calls > 0 {
				accounts[k.account] += c.calls
				services[k.service] += c.calls
			}
		}
	}
	s.ByAccount, s.ByService = shares(accounts), shares(services)
	return s
}

func shares(calls map[string]int) []Share {
	out := make([]Share, 0, len(calls))
	for name, n := range calls {
		out = append(out, Share{name, n})
	}
	slices.SortFunc(out, func(a, b Share) int {
		return cmp.Or(cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Name, b.Name))
	})
	return out
}
