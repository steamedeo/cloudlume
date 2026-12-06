package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/steamedeo/cloudlume/internal/model"
)

func sampleResources() []model.Resource {
	return []model.Resource{
		{
			Provider: "aws", Account: "prod", AccountID: "111111111111", Region: "us-east-1",
			Category: model.CategoryLambda, Type: "lambda-function", ID: "orders",
			ARN:  "arn:aws:lambda:us-east-1:111111111111:function:orders",
			Name: "orders", Status: "active", Health: model.HealthOK, Exposure: "function URL, auth NONE",
			Details: []model.Detail{{Label: "Runtime", Value: "go1.x"}},
			Tags:    map[string]string{"app": "shop"},
			Aliases: []string{"orders-alias"},
			Relations: []model.Relation{
				{Kind: model.RelUsesRole, Target: "arn:aws:iam::111111111111:role/orders", Via: "execution role"},
				{Kind: model.RelTriggers, Target: "arn:aws:sqs:us-east-1:111111111111:q", Incoming: true},
			},
		},
		{
			Provider: "aws", Account: "prod", Region: "us-east-1",
			Category: model.CategoryNetwork, Type: "dns-record", ID: "Z1/www.example.com/A",
			Name: "www.example.com", Status: "A", Health: model.HealthOK,
		},
	}
}

func snapshot(at time.Time, scope string, rs []model.Resource) model.Snapshot {
	return model.Snapshot{Provider: "aws", Account: "prod", Scope: scope, ScannedAt: at, Resources: rs}
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, filepath.Join(t.TempDir(), "cloudlume.db"))
	repo := db.Snapshots()

	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	diff, err := repo.Save(ctx, snapshot(at, "us-east-1", sampleResources()))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if diff != nil {
		t.Fatal("the first scan has nothing to compare with")
	}

	got, err := repo.Latest(ctx)
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Latest returned %d snapshots, want 1", len(got))
	}
	if !got[0].ScannedAt.Equal(at) || got[0].Scope != "us-east-1" {
		t.Fatalf("snapshot header = %+v", got[0])
	}
	if !reflect.DeepEqual(got[0].Resources, sampleResources()) {
		t.Fatalf("resources did not round-trip:\n got %+v\nwant %+v", got[0].Resources, sampleResources())
	}
}

func TestSnapshotDiffAgainstPreviousScanOfSameScope(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, filepath.Join(t.TempDir(), "cloudlume.db"))
	repo := db.Snapshots()
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	if _, err := repo.Save(ctx, snapshot(t0, "us-east-1", sampleResources())); err != nil {
		t.Fatal(err)
	}

	next := sampleResources()
	next[0].Status = "failed"
	next = next[:1] // the DNS record is gone
	next = append(next, model.Resource{Provider: "aws", Account: "prod", ARN: "arn:new", Name: "new"})
	diff, err := repo.Save(ctx, snapshot(t0.Add(time.Hour), "us-east-1", next))
	if err != nil {
		t.Fatal(err)
	}
	if diff == nil {
		t.Fatal("a second scan of the same scope should be diffed")
	}
	if !diff.Since.Equal(t0) || len(diff.Added) != 1 || len(diff.Removed) != 1 || len(diff.Changed) != 1 {
		t.Fatalf("diff = %+v", diff)
	}

	// A different scope (regions changed) is a new baseline.
	diff, err = repo.Save(ctx, snapshot(t0.Add(2*time.Hour), "eu-west-1,us-east-1", next))
	if err != nil {
		t.Fatal(err)
	}
	if diff != nil {
		t.Fatalf("a scan with a new scope must not be diffed, got %+v", diff)
	}
}

func TestSnapshotPruning(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, filepath.Join(t.TempDir(), "cloudlume.db"))
	repo := db.Snapshots()
	repo.keep = 3

	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if _, err := repo.Save(ctx, snapshot(t0.Add(time.Duration(i)*time.Hour), "us-east-1", sampleResources())); err != nil {
			t.Fatal(err)
		}
	}

	var scans, resources, edges int
	for table, n := range map[string]*int{"scans": &scans, "resources": &resources, "edges": &edges} {
		if err := db.sql.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(n); err != nil {
			t.Fatal(err)
		}
	}
	if scans != 3 || resources != 3*2 || edges != 3*2 {
		t.Fatalf("after pruning: %d scans, %d resources, %d edges; want 3, 6, 6", scans, resources, edges)
	}

	got, err := repo.Latest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !got[0].ScannedAt.Equal(t0.Add(4 * time.Hour)) {
		t.Fatalf("latest snapshot is from %v, want the newest", got[0].ScannedAt)
	}
}
