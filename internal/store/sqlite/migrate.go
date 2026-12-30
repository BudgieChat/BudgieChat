package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var migrations embed.FS

// proPrefix marks the Pro module's migrations in schema_migrations. They make
// only pro_ tables of their own, so the open build runs on a database that has them.
const proPrefix = "pro_"

type migration struct {
	version string
	fsys    fs.FS
	file    string
}

// migrationsIn is the migrations of fsys that match pattern, in name order.
func migrationsIn(fsys fs.FS, pattern, prefix string) ([]migration, error) {
	files, err := fs.Glob(fsys, pattern)
	var ms []migration
	for _, f := range files {
		ms = append(ms, migration{prefix + strings.TrimSuffix(path.Base(f), ".sql"), fsys, f})
	}
	return ms, err
}

// migrateFS applies the files in migrations/ of core, then the *.sql of pro
// (nil for none), that are not applied yet, each in its own transaction. Before
// it changes a database that has data it saves a copy next to it, since
// migrations only go forward.
func migrateFS(ctx context.Context, s *Store, core, pro fs.FS) error {
	_, err := s.w.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY,
		applied_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
	)`)
	if err != nil {
		return err
	}
	applied, err := query(ctx, s.w, scanString, "SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		return err
	}
	known, err := migrationsIn(core, "migrations/*.sql", "")
	if err != nil {
		return err
	}
	if pro != nil {
		more, err := migrationsIn(pro, "*.sql", proPrefix)
		if err != nil {
			return err
		}
		known = append(known, more...)
	}
	var pending []migration
	for _, m := range known {
		if !slices.Contains(applied, m.version) {
			pending = append(pending, m)
		}
	}
	// an older binary on a newer database could write rows the new schema does not expect
	for _, v := range applied {
		isKnown := slices.ContainsFunc(known, func(m migration) bool { return m.version == v })
		if !isKnown && (pro != nil || !strings.HasPrefix(v, proPrefix)) {
			return fmt.Errorf("the database has migration %s that this version does not know; run a newer version", v)
		}
	}
	copied := len(pending) > 0 && len(applied) > 0
	if copied {
		if err := s.snapshot(ctx, pending[0].version); err != nil {
			return fmt.Errorf("copy before migration: %w", err)
		}
	}
	for _, m := range pending {
		body, err := fs.ReadFile(m.fsys, m.file)
		if err != nil {
			return err
		}
		if err := apply(ctx, s.w, m.version, string(body)); err != nil {
			return fmt.Errorf("migration %s: %w", m.version, err)
		}
		slog.Info("migration applied", "version", m.version)
	}
	if copied {
		s.dropOldSnapshots(pending[0].version)
	}
	return nil
}

// apply runs one migration in its own transaction with foreign keys off, as
// SQLite's 12 step table rebuild needs: the pragma does nothing inside a
// transaction, and with keys on, dropping the old table runs its ON DELETE
// CASCADEs (rebuilding users would delete every session). The keys are checked
// before commit, so a migration cannot leave a new broken reference behind.
func apply(ctx context.Context, db *sql.DB, version, body string) error {
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	// the writer connection is shared: keys go back on whatever happens
	defer c.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON")
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// only what this migration breaks counts: an old broken row must not stop every upgrade.
	// The check reads every table with a key, twice, so it runs only for a body that
	// writes or drops rows; creating an index or adding a column breaks nothing.
	check := writesRows(body)
	broken := func() (n int, err error) {
		if !check {
			return 0, nil
		}
		return n, tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&n)
	}
	before, err := broken()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, body); err != nil {
		return err
	}
	after, err := broken()
	if err != nil {
		return err
	}
	if after > before {
		return fmt.Errorf("%d more rows point at rows that are not there", after-before)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", version); err != nil {
		return err
	}
	return tx.Commit()
}

// writesRows says if a migration has a statement that can leave a reference
// broken. A false yes only costs a check.
func writesRows(body string) bool {
	b := strings.ToUpper(body)
	for _, w := range []string{"INSERT", "UPDATE", "DELETE", "DROP", "REPLACE"} {
		if strings.Contains(b, w) {
			return true
		}
	}
	return false
}

func (s *Store) backups() string { return filepath.Join(filepath.Dir(s.path), "backups") }

// snapshot copies the database to backups/pre-<version>.db. A copy from an
// earlier failed try is replaced: data may have been written since.
func (s *Store) snapshot(ctx context.Context, version string) error {
	if err := os.MkdirAll(s.backups(), 0o700); err != nil {
		return err
	}
	dst := filepath.Join(s.backups(), "pre-"+version+".db")
	if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	_, err := s.w.ExecContext(ctx, "VACUUM INTO ?", dst)
	if err == nil {
		slog.Info("database copied before migration", "path", dst)
	}
	return err
}

// dropOldSnapshots keeps only the copy of the last upgrade: going back means
// the binary before it plus that copy, so older copies only fill the disk.
func (s *Store) dropOldSnapshots(version string) {
	keep := "pre-" + version + ".db"
	old, _ := filepath.Glob(filepath.Join(s.backups(), "pre-*.db"))
	for _, p := range old {
		if filepath.Base(p) != keep {
			if err := os.Remove(p); err != nil {
				slog.Warn("old database copy not removed", "path", p, "err", err)
			}
		}
	}
}

// snapshotFor is how long the copy of the last upgrade stays: it still has the
// data of accounts deleted since.
const snapshotFor = 30 * 24 * time.Hour

// DropExpiredSnapshots deletes copies older than snapshotFor.
func (s *Store) DropExpiredSnapshots(context.Context) error {
	old, err := filepath.Glob(filepath.Join(s.backups(), "pre-*.db"))
	for _, p := range old {
		if info, serr := os.Stat(p); serr == nil && time.Since(info.ModTime()) > snapshotFor {
			err = errors.Join(err, os.Remove(p))
		}
	}
	return err
}
