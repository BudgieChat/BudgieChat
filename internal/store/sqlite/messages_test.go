package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Prune walks the (workspace_id, rev) primary key up to the first change to keep,
// not every change of the workspace.
func TestPruneChanges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	// 1 and 2 old in workspace 1, 3 new; 4 old in workspace 2
	for i, c := range []struct {
		ws  int64
		age time.Duration
	}{{1, 48 * time.Hour}, {1, 25 * time.Hour}, {1, time.Hour}, {2, 48 * time.Hour}} {
		if _, err := s.w.ExecContext(ctx, "INSERT INTO changes (workspace_id, rev, channel_id, message_id, created_at) VALUES (?, ?, 1, ?, ?)",
			c.ws, i+1, i+1, now.Add(-c.age)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Messages().PruneChanges(ctx, 1, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var left string
	s.w.QueryRowContext(ctx, "SELECT group_concat(rev) FROM (SELECT rev FROM changes ORDER BY rev)").Scan(&left)
	if left != "3,4" {
		t.Fatalf("left: %s", left)
	}
	// nothing newer than the cutoff: the workspace's whole log goes
	if err := s.Messages().PruneChanges(ctx, 1, now); err != nil {
		t.Fatal(err)
	}
	s.w.QueryRowContext(ctx, "SELECT group_concat(rev) FROM changes").Scan(&left)
	if left != "4" {
		t.Fatalf("left after all: %s", left)
	}

	rows, err := s.w.QueryContext(ctx, "EXPLAIN QUERY PLAN "+pruneChanges, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		rows.Scan(&id, &parent, &unused, &detail)
		plan = append(plan, detail)
	}
	t.Logf("plan: %q", plan)
	if !strings.Contains(strings.Join(plan, "\n"), "sqlite_autoindex_changes_1 (workspace_id=? AND rev<?)") {
		t.Fatalf("prune reads the whole log of the workspace: %q", plan)
	}
}
