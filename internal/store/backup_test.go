package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/steamedeo/cloudlume/internal/model"
)

func backupNames(t *testing.T, dbPath string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(dbPath), backupDir))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestBackupKeepsNewestAndRestores(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cloudlume.db")
	db := openTestDB(t, path) // stays open: recent writes are only in the WAL
	start := time.Date(2026, 12, 19, 20, 0, 0, 0, time.UTC)

	if err := backupAt(ctx, path, 3, start); err != nil {
		t.Fatal(err)
	}
	// A file the user put there must survive pruning.
	mine := filepath.Join(filepath.Dir(path), backupDir, "cloudlume-before-upgrade.db")
	if err := os.WriteFile(mine, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	edge := model.Edge{From: "fn", Kind: model.RelReads, To: "table"}
	if err := db.Links().Add(ctx, edge); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		if err := backupAt(ctx, path, 3, start.AddDate(0, 0, i)); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{
		"cloudlume-2026-12-21.db",
		"cloudlume-2026-12-22.db",
		"cloudlume-2026-12-23.db",
		"cloudlume-before-upgrade.db",
	}
	got := backupNames(t, path)
	if len(got) != len(want) {
		t.Fatalf("backups = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backups = %v, want %v", got, want)
		}
	}

	restored := openTestDB(t, filepath.Join(filepath.Dir(path), backupDir, want[2]))
	links, err := restored.Links().List(ctx)
	if err != nil || len(links) != 1 || links[0] != edge {
		t.Fatalf("restored links = %v, %v", links, err)
	}
}

func TestBackupKeepsFirstCopyOfTheDay(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cloudlume.db")
	db := openTestDB(t, path)
	edge := model.Edge{From: "fn", Kind: model.RelReads, To: "table"}
	if err := db.Links().Add(ctx, edge); err != nil {
		t.Fatal(err)
	}

	morning := time.Date(2026, 12, 19, 8, 0, 0, 0, time.Local)
	if err := backupAt(ctx, path, 3, morning); err != nil {
		t.Fatal(err)
	}
	if err := db.Links().Delete(ctx, edge); err != nil {
		t.Fatal(err)
	}
	if err := backupAt(ctx, path, 3, morning.Add(10*time.Hour)); err != nil {
		t.Fatal(err)
	}

	names := backupNames(t, path)
	if len(names) != 1 {
		t.Fatalf("want one backup for the day, got %v", names)
	}
	restored := openTestDB(t, filepath.Join(filepath.Dir(path), backupDir, names[0]))
	if links, err := restored.Links().List(ctx); err != nil || len(links) != 1 {
		t.Fatalf("the morning's copy should still have the deleted link: %v, %v", links, err)
	}
}

func TestBackupSkipsWhenNothingToDo(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cloudlume.db")
	if err := Backup(ctx, path, 3); err != nil {
		t.Fatalf("first run, no database yet: %v", err)
	}
	openTestDB(t, path)
	if err := Backup(ctx, path, 0); err != nil {
		t.Fatalf("disabled: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), backupDir)); !os.IsNotExist(err) {
		t.Fatalf("no backup folder should be created, got %v", err)
	}
}

func TestFailedBackupKeepsOldOnes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cloudlume.db")
	db := openTestDB(t, path)
	if err := backupAt(ctx, path, 1, time.Now().AddDate(0, 0, -1)); err != nil {
		t.Fatal(err)
	}
	before := backupNames(t, path)
	_ = db.Close()

	if err := os.WriteFile(path, []byte("this is not a sqlite database, it was corrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, path, 1); err == nil {
		t.Fatal("backing up a corrupt database should fail")
	}
	after := backupNames(t, path)
	if len(after) != 1 || after[0] != before[0] {
		t.Fatalf("the good backup should be all that is left: %v, want %v", after, before)
	}
}
