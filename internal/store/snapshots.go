package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/steamedeo/cloudlume/internal/model"
)

// defaultKeepScans is how many scans per account are kept. Older ones are
// pruned on save: history is for "what changed recently", not an archive.
const defaultKeepScans = 20

const timeLayout = time.RFC3339Nano

// SnapshotRepo stores each account scan with its resources and relations,
// so the last known state shows instantly at startup and every scan can
// be compared with the one before it.
type SnapshotRepo struct {
	db   *sql.DB
	keep int
}

// Save records snap as the account's newest scan and returns how it
// differs from the previous scan of the same scope, or nil when there is
// no such scan to compare with (first scan, or the scope changed).
func (r *SnapshotRepo) Save(ctx context.Context, snap model.Snapshot) (*model.Diff, error) {
	prevID, prevAt, err := r.latestScan(ctx, snap.Provider, snap.Account, snap.Scope)
	if err != nil {
		return nil, err
	}
	var diff *model.Diff
	if prevID != 0 {
		before, err := r.loadResources(ctx, prevID)
		if err != nil {
			return nil, err
		}
		added, removed, changed := model.DiffResources(before, snap.Resources)
		diff = &model.Diff{Account: snap.Account, Since: prevAt, Added: added, Removed: removed, Changed: changed}
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("save snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO scans (provider, account, scope, scanned_at, resources) VALUES (?, ?, ?, ?, ?)`,
		snap.Provider, snap.Account, snap.Scope, snap.ScannedAt.UTC().Format(timeLayout), len(snap.Resources))
	if err != nil {
		return nil, fmt.Errorf("save snapshot: %w", err)
	}
	scanID, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("save snapshot: %w", err)
	}

	resStmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO resources
		(scan_id, key, account_id, region, category, type, id, arn, name, status, health, details, tags, aliases, exposure)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return nil, fmt.Errorf("save snapshot: %w", err)
	}
	defer func() { _ = resStmt.Close() }()
	edgeStmt, err := tx.PrepareContext(ctx, `INSERT INTO edges
		(scan_id, holder, kind, target, via, incoming, ord) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return nil, fmt.Errorf("save snapshot: %w", err)
	}
	defer func() { _ = edgeStmt.Close() }()

	for _, rs := range snap.Resources {
		key := rs.Key()
		if _, err := resStmt.ExecContext(ctx, scanID, key, rs.AccountID, rs.Region, string(rs.Category),
			rs.Type, rs.ID, rs.ARN, rs.Name, rs.Status, string(rs.Health),
			mustJSON(rs.Details), mustJSON(rs.Tags), mustJSON(rs.Aliases), rs.Exposure); err != nil {
			return nil, fmt.Errorf("save resource %s: %w", key, err)
		}
		for i, rel := range rs.Relations {
			if _, err := edgeStmt.ExecContext(ctx, scanID, key, string(rel.Kind), rel.Target, rel.Via,
				boolInt(rel.Incoming), i); err != nil {
				return nil, fmt.Errorf("save relation of %s: %w", key, err)
			}
		}
	}

	// Keep the newest r.keep scans of this account, whatever their scope.
	if _, err := tx.ExecContext(ctx, `DELETE FROM scans WHERE provider = ? AND account = ? AND id NOT IN (
			SELECT id FROM scans WHERE provider = ? AND account = ? ORDER BY id DESC LIMIT ?)`,
		snap.Provider, snap.Account, snap.Provider, snap.Account, r.keep); err != nil {
		return nil, fmt.Errorf("prune snapshots: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("save snapshot: %w", err)
	}
	return diff, nil
}

// Latest returns every account's most recent snapshot.
func (r *SnapshotRepo) Latest(ctx context.Context) ([]model.Snapshot, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT s.id, s.provider, s.account, s.scope, s.scanned_at
		FROM scans s
		JOIN (SELECT provider, account, MAX(id) AS id FROM scans GROUP BY provider, account) latest
		  ON latest.id = s.id
		ORDER BY s.provider, s.account`)
	if err != nil {
		return nil, fmt.Errorf("load snapshots: %w", err)
	}
	type head struct {
		id   int64
		snap model.Snapshot
	}
	var heads []head
	for rows.Next() {
		var h head
		var at string
		if err := rows.Scan(&h.id, &h.snap.Provider, &h.snap.Account, &h.snap.Scope, &at); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("load snapshots: %w", err)
		}
		h.snap.ScannedAt, _ = time.Parse(timeLayout, at)
		heads = append(heads, h)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("load snapshots: %w", err)
	}

	out := make([]model.Snapshot, 0, len(heads))
	for _, h := range heads {
		rs, err := r.loadResources(ctx, h.id)
		if err != nil {
			return nil, err
		}
		for i := range rs {
			rs[i].Provider, rs[i].Account = h.snap.Provider, h.snap.Account
		}
		h.snap.Resources = rs
		out = append(out, h.snap)
	}
	return out, nil
}

func (r *SnapshotRepo) latestScan(ctx context.Context, provider, account, scope string) (int64, time.Time, error) {
	var id int64
	var at string
	err := r.db.QueryRowContext(ctx, `SELECT id, scanned_at FROM scans
		WHERE provider = ? AND account = ? AND scope = ? ORDER BY id DESC LIMIT 1`,
		provider, account, scope).Scan(&id, &at)
	if err == sql.ErrNoRows {
		return 0, time.Time{}, nil
	}
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("find previous scan: %w", err)
	}
	t, _ := time.Parse(timeLayout, at)
	return id, t, nil
}

func (r *SnapshotRepo) loadResources(ctx context.Context, scanID int64) ([]model.Resource, error) {
	var provider, account string
	if err := r.db.QueryRowContext(ctx, `SELECT provider, account FROM scans WHERE id = ?`, scanID).
		Scan(&provider, &account); err != nil {
		return nil, fmt.Errorf("load scan %d: %w", scanID, err)
	}

	rows, err := r.db.QueryContext(ctx, `SELECT key, account_id, region, category, type, id, arn, name,
		status, health, details, tags, aliases, exposure FROM resources WHERE scan_id = ? ORDER BY rowid`, scanID)
	if err != nil {
		return nil, fmt.Errorf("load resources: %w", err)
	}
	var out []model.Resource
	byKey := map[string]int{}
	for rows.Next() {
		var res model.Resource
		var key, category, health, details, tags, aliases string
		if err := rows.Scan(&key, &res.AccountID, &res.Region, &category, &res.Type, &res.ID, &res.ARN,
			&res.Name, &res.Status, &health, &details, &tags, &aliases, &res.Exposure); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("load resources: %w", err)
		}
		res.Provider, res.Account = provider, account
		res.Category, res.Health = model.Category(category), model.Health(health)
		_ = json.Unmarshal([]byte(details), &res.Details)
		_ = json.Unmarshal([]byte(tags), &res.Tags)
		_ = json.Unmarshal([]byte(aliases), &res.Aliases)
		byKey[key] = len(out)
		out = append(out, res)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("load resources: %w", err)
	}

	edges, err := r.db.QueryContext(ctx, `SELECT holder, kind, target, via, incoming FROM edges
		WHERE scan_id = ? ORDER BY holder, ord`, scanID)
	if err != nil {
		return nil, fmt.Errorf("load relations: %w", err)
	}
	defer func() { _ = edges.Close() }()
	for edges.Next() {
		var holder, kind, target, via string
		var incoming int
		if err := edges.Scan(&holder, &kind, &target, &via, &incoming); err != nil {
			return nil, fmt.Errorf("load relations: %w", err)
		}
		if i, ok := byKey[holder]; ok {
			out[i].Relations = append(out[i].Relations, model.Relation{
				Kind: model.RelationKind(kind), Target: target, Via: via, Incoming: incoming == 1,
			})
		}
	}
	return out, edges.Err()
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
