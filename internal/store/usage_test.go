package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/steamedeo/cloudlume/internal/usage"
)

func TestUsageAddsUpPerDayAndDropsOldDays(t *testing.T) {
	ctx := context.Background()
	repo := openTestDB(t, filepath.Join(t.TempDir(), "cloudlume.db")).Usage()
	today := time.Now().Format(time.DateOnly)
	old := time.Now().AddDate(0, 0, -usage.KeepDays-2).Format(time.DateOnly)
	rec := func(day string, calls, metrics int) usage.Record {
		return usage.Record{Day: day, Provider: "aws", Account: "prod", Service: "Lambda", Calls: calls, Metrics: metrics}
	}
	for _, r := range []usage.Record{rec(old, 9, 0), rec(today, 2, 1), rec(today, 3, 4)} {
		if err := repo.Add(ctx, []usage.Record{r}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.Since(ctx, today)
	if err != nil || len(got) != 1 || got[0] != rec(today, 5, 5) {
		t.Errorf("today = %+v, %v", got, err)
	}
	if got, _ := repo.Since(ctx, old); len(got) != 1 {
		t.Errorf("old day should be dropped, got %+v", got)
	}
}
