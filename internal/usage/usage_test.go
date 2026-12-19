package usage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type memRepo struct {
	mu   sync.Mutex
	rows map[key]count
	fail bool
}

func (r *memRepo) Add(_ context.Context, records []Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail {
		return errors.New("disk full")
	}
	for _, x := range records {
		k := key{x.Day, x.Provider, x.Account, x.Service}
		r.rows[k] = count{r.rows[k].calls + x.Calls, r.rows[k].metrics + x.Metrics}
	}
	return nil
}

func (r *memRepo) Since(_ context.Context, day string) ([]Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Record
	for k, c := range r.rows {
		if k.day >= day {
			out = append(out, Record{k.day, k.provider, k.account, k.service, c.calls, c.metrics})
		}
	}
	return out, nil
}

func TestCountsSurviveRestartAndAddUpAcrossCopies(t *testing.T) {
	ctx := context.Background()
	repo := &memRepo{rows: map[key]count{}}
	a, b := NewMeter(repo), NewMeter(repo)
	a.RecordCalls("aws", "prod", "Lambda", 3, 0)
	b.RecordCalls("aws", "dev", "S3", 5, 2)
	for _, m := range []*Meter{a, b, a} {
		if err := m.Flush(ctx); err != nil {
			t.Fatal(err)
		}
	}
	got := a.Today()
	if got.Calls != 8 || got.Metrics != 2 || got.ByAccount[0] != (Share{"dev", 5}) || got.ByService[1] != (Share{"Lambda", 3}) {
		t.Errorf("summary = %+v", got)
	}
	restarted := NewMeter(repo)
	_ = restarted.Flush(ctx)
	if restarted.Today().Calls != 8 {
		t.Errorf("after a restart: %+v", restarted.Today())
	}
}

func TestNothingIsLostOrCountedTwice(t *testing.T) {
	ctx := context.Background()
	repo := &memRepo{rows: map[key]count{}, fail: true}
	m := NewMeter(repo)
	m.RecordCalls("aws", "prod", "Lambda", 1, 0)
	if m.Flush(ctx) == nil || m.Today().Calls != 1 || m.Today().Err == nil {
		t.Fatalf("a failed save should keep the count and say so: %+v", m.Today())
	}
	repo.fail = false

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for range 50 {
				m.RecordCalls("aws", "prod", "Lambda", 1, 0)
			}
			_ = m.Flush(ctx)
		})
	}
	wg.Wait()
	_ = m.Flush(ctx)
	fresh := NewMeter(repo)
	_ = fresh.Flush(ctx)
	if m.Today().Calls != 1001 || fresh.Today().Calls != 1001 || m.Today().Err != nil {
		t.Errorf("counted %d, stored %d, want 1001", m.Today().Calls, fresh.Today().Calls)
	}
}

func TestCountStartsOverEachDay(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 59, 0, 0, time.Local)
	m := NewMeter(&memRepo{rows: map[key]count{}})
	m.now = func() time.Time { return now }
	m.RecordCalls("aws", "prod", "Lambda", 7, 0)
	now = now.Add(2 * time.Minute)
	if got := m.Today().Calls; got != 0 {
		t.Errorf("%d calls carried over midnight", got)
	}
}

func TestHistoryListsDaysNewestFirst(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	m := NewMeter(&memRepo{rows: map[key]count{}})
	m.now = func() time.Time { return now }
	for _, back := range []int{40, 3, 1} {
		now = time.Date(2026, 12, 19-back, 12, 0, 0, 0, time.Local)
		m.RecordCalls("aws", "prod", "Lambda", back, 0)
	}
	now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	days, err := m.History(ctx, 30)
	if err != nil || len(days) != 3 {
		t.Fatalf("days = %+v, %v", days, err)
	}
	for i, want := range []struct {
		day   string
		calls int
	}{{"2026-12-19", 0}, {"2026-12-18", 1}, {"2026-12-16", 3}} {
		if days[i].Day != want.day || days[i].Calls != want.calls {
			t.Errorf("day %d = %+v, want %+v", i, days[i], want)
		}
	}
}
