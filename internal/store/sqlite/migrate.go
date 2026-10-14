package sqlite

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/budgiechat/budgiechat/store"
)

//go:embed migrations/*.sql
var migrations embed.FS

// migrate applies the files in migrations/ that are not applied yet, in name
// order, each in its own transaction. Before it changes a database that has
// data it saves a copy next to it, since migrations only go forward.
func (s *Store) migrate(ctx context.Context) error {
	return migrateFS(ctx, s, migrations)
}

func migrateFS(ctx context.Context, s *Store, fsys fs.FS) error {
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
	files, err := fs.Glob(fsys, "migrations/*.sql")
	if err != nil {
		return err
	}
	var known, pending []string
	for _, f := range files {
		v := strings.TrimSuffix(filepath.Base(f), ".sql")
		known = append(known, v)
		if !slices.Contains(applied, v) {
			pending = append(pending, v)
		}
	}
	// an older binary on a newer database could write rows the new schema does not expect
	for _, v := range applied {
		if !slices.Contains(known, v) {
			return fmt.Errorf("the database has migration %s that this version does not know; run a newer version", v)
		}
	}
	copied := len(pending) > 0 && len(applied) > 0
	if copied {
		if err := s.snapshot(ctx, pending[0]); err != nil {
			return fmt.Errorf("copy before migration: %w", err)
		}
	}
	for _, v := range pending {
		body, err := fs.ReadFile(fsys, "migrations/"+v+".sql")
		if err != nil {
			return err
		}
		err = s.Tx(ctx, func(tx store.Store) error {
			q := tx.(*Store).tx
			if _, err := q.ExecContext(ctx, string(body)); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", v)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", v, err)
		}
		slog.Info("migration applied", "version", v)
	}
	if copied {
		s.dropOldSnapshots(pending[0])
	}
	return nil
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
