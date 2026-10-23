package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckpoint(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "budgie.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	size := func() int64 {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}

	// ~250 pages, under the writer's own limit: the rows stay in the wal
	before := size()
	if _, err := s.w.ExecContext(ctx, `CREATE TABLE t (x BLOB);
		WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < 1000)
		INSERT INTO t SELECT randomblob(1000) FROM c`); err != nil {
		t.Fatal(err)
	}
	if got := size(); got != before {
		t.Fatalf("the writer checkpointed: %d -> %d bytes", before, got)
	}

	// copied by the checkpoint connection, the writer is not involved
	if err := s.Checkpoint(ctx); err != nil {
		t.Fatal(err)
	}
	if got := size(); got < before+900_000 {
		t.Fatalf("checkpoint did not copy the wal: %d -> %d bytes", before, got)
	}
}

// Optimize gives up on the wal quickly behind a long read and never holds the
// writer meanwhile; with no reader it empties the wal.
func TestOptimizeBehindReader(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "budgie.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.w.ExecContext(ctx, "CREATE TABLE t (x INTEGER); INSERT INTO t VALUES (1)")
	rd, err := s.r.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	rd.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&n) // holds a snapshot
	s.w.ExecContext(ctx, "INSERT INTO t VALUES (2)")           // a frame the reader does not see

	start := time.Now()
	if err := s.Optimize(ctx); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("optimize waited %v behind the reader", took)
	}
	start = time.Now()
	if _, err := s.w.ExecContext(ctx, "INSERT INTO t VALUES (3)"); err != nil || time.Since(start) > time.Second {
		t.Fatalf("write after optimize: %v after %v", err, time.Since(start))
	}
	rd.Rollback()
	if err := s.Optimize(ctx); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path + "-wal"); err != nil || fi.Size() != 0 {
		t.Fatalf("wal after optimize with no reader: %v %v", fi.Size(), err)
	}
}
