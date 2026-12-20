package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/steamedeo/cloudlume/internal/settings"
)

func openTestDB(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestLoadReturnsDefaultsOnFreshDatabase(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "nested", "cloudlume.db"))

	got, err := db.Settings().Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.Equal(settings.Default()) {
		t.Fatalf("Load on fresh db = %+v, want defaults %+v", got, settings.Default())
	}
}

func TestSaveThenLoadRoundTripsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cloudlume.db")

	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	want := settings.Settings{Regions: []string{"us-east-1", "eu-west-1"}}
	if err := db.Settings().Save(ctx, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// Overwrite once to exercise the upsert path.
	want.Regions = append(want.Regions, "ap-southeast-2")
	want.HiddenAccounts = []string{"sandbox"}
	want.DailyCalls, want.DailyMetrics = 123, 0
	want.LookBack = 72 * time.Hour
	want.ManualScan = true
	if err := db.Settings().Save(ctx, want); err != nil {
		t.Fatalf("Save (update): %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopening must not re-run migrations or lose data.
	db = openTestDB(t, path)
	got, err := db.Settings().Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	wantRegions := []string{"ap-southeast-2", "eu-west-1", "us-east-1"}
	if !reflect.DeepEqual(got.Regions, wantRegions) {
		t.Fatalf("regions after reopen = %v, want %v", got.Regions, wantRegions)
	}
	if got.LookBack != want.LookBack {
		t.Fatalf("look back after reopen = %v, want %v", got.LookBack, want.LookBack)
	}
	if !got.ManualScan {
		t.Fatal("manual scan was lost after reopen")
	}
	if got.DailyCalls != 123 || got.DailyMetrics != 0 {
		t.Fatalf("limits after reopen = %d, %d: a removed limit must not turn into the default", got.DailyCalls, got.DailyMetrics)
	}
	if !reflect.DeepEqual(got.HiddenAccounts, want.HiddenAccounts) {
		t.Fatalf("hidden accounts after reopen = %v, want %v", got.HiddenAccounts, want.HiddenAccounts)
	}
}

func TestSaveRejectsInvalidSettings(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "cloudlume.db"))
	err := db.Settings().Save(context.Background(), settings.Settings{})
	if !errors.Is(err, settings.ErrNoRegions) {
		t.Fatalf("Save(empty) = %v, want ErrNoRegions", err)
	}
}

func TestMigrationsRecordSchemaVersion(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "cloudlume.db"))
	v, err := db.schemaVersion(context.Background())
	if err != nil {
		t.Fatalf("schemaVersion: %v", err)
	}
	if v != len(migrations) {
		t.Fatalf("schema version = %d, want %d", v, len(migrations))
	}
}
