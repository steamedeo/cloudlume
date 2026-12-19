package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/steamedeo/cloudlume/internal/model"
)

func TestLinksRoundTripAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cloudlume.db")
	a := model.Edge{From: "fn", Kind: model.RelReads, To: "table"}
	b := model.Edge{From: "fn", Kind: model.RelWrites, To: "bucket"}

	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Links().Add(ctx, a, b); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := db.Links().Add(ctx, a); err != nil {
		t.Fatalf("adding an existing link should be a no-op: %v", err)
	}
	// A scan must not disturb them.
	if _, err := db.Snapshots().Save(ctx, model.Snapshot{Provider: "aws", Account: "prod"}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	db = openTestDB(t, path)
	got, err := db.Links().List(ctx)
	if err != nil || !reflect.DeepEqual(got, []model.Edge{a, b}) {
		t.Fatalf("List = %v, %v", got, err)
	}

	for i := 0; i < 2; i++ { // the second delete finds nothing
		if err := db.Links().Delete(ctx, a); err != nil {
			t.Fatalf("Delete: %v", err)
		}
	}
	if got, _ = db.Links().List(ctx); !reflect.DeepEqual(got, []model.Edge{b}) {
		t.Fatalf("after delete: %v", got)
	}
}

func TestLinksAddIsAllOrNothing(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, filepath.Join(t.TempDir(), "cloudlume.db"))
	err := db.Links().Add(ctx,
		model.Edge{From: "fn", Kind: model.RelReads, To: "table"},
		model.Edge{From: "fn", Kind: model.RelReads, To: "fn"})
	if err == nil {
		t.Fatal("a self link should be rejected")
	}
	if got, _ := db.Links().List(ctx); len(got) != 0 {
		t.Fatalf("nothing should be saved, got %v", got)
	}
}
