// Package sqlite is the store on one SQLite file, through ncruces/go-sqlite3 (no cgo).
// Writes go through one connection, reads through a few more; WAL lets them run together.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"

	"github.com/ncruces/go-sqlite3"
	_ "github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"
	"github.com/ncruces/go-sqlite3/ext/hash"

	"github.com/budgiechat/budgiechat/internal/id"
	"github.com/budgiechat/budgiechat/store"
)

func init() {
	sqlite3.AutoExtension(fts5.Register)
	sqlite3.AutoExtension(hash.Register) // sha256() for the relay uid, see users.go
}

// readers: more than a few made the lock cost grow faster than reads under load
const readers = 4

// Store implements store.Store. Inside Tx, tx is set and every query uses it.
type Store struct {
	w, r *sql.DB
	ck   *sql.DB // background checkpoints, so the writer's own ones find little to copy
	tx   *sql.Tx
	path string
	ids  *id.Gen
}

// idTables are the tables whose ids come from ids.
var idTables = []string{"workspaces", "users", "sessions", "invites", "channels", "messages", "files", "user_keys", "reminders", "webhooks", "erasures", "reports"}

var _ store.Store = (*Store)(nil)

// Open opens (or creates) the database file and brings its schema up to date.
func Open(ctx context.Context, path string) (*Store, error) {
	return OpenPro(ctx, path, nil)
}

// OpenPro is Open that also applies the Pro module's migrations, nil for none.
func OpenPro(ctx context.Context, path string, pro fs.FS) (*Store, error) {
	// times are unix milliseconds; foreign keys are off unless every connection turns them on
	dsn := "file:" + strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path) +
		"?_timefmt=unixepoch_milli&_pragma=busy_timeout(10000)&_pragma=journal_mode(wal)" +
		"&_pragma=synchronous(normal)&_pragma=foreign_keys(on)" +
		"&_pragma=journal_size_limit(67108864)" + // after a checkpoint the wal shrinks back to 64 MB
		// a deleted message's text is zeroed in the pages it touches anyway, at no extra io
		"&_pragma=secure_delete(fast)"
	w, err := sql.Open("sqlite3", dsn+"&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	r, err := sql.Open("sqlite3", dsn+"&_pragma=query_only(on)")
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(readers)
	r.SetMaxIdleConns(readers) // a new connection is a new wasm instance; keep them
	ck, err := sql.Open("sqlite3", dsn)
	if err != nil {
		w.Close()
		r.Close()
		return nil, err
	}
	ck.SetMaxOpenConns(1)
	s := &Store{w: w, r: r, ck: ck, path: path}
	if err := migrateFS(ctx, s, migrations, pro); err != nil {
		s.Close()
		return nil, err
	}
	var last int64
	for _, t := range idTables {
		var n int64
		if err := w.QueryRowContext(ctx, "SELECT coalesce(max(id), 0) FROM "+t).Scan(&n); err != nil {
			s.Close()
			return nil, err
		}
		last = max(last, n)
	}
	s.ids = id.NewGen(last)
	return s, nil
}

// newID is the id of a new row. Call it inside atomic, right before the insert:
// the writer is held then, so ids grow in commit order.
func (s *Store) newID() int64 {
	if s.tx == nil {
		panic("sqlite: newID outside a transaction")
	}
	return s.ids.Next()
}

func (s *Store) Close() error {
	return errors.Join(s.ck.Close(), s.r.Close(), s.w.Close())
}

// Checkpoint copies the wal into the database file beside the writer. The writer still
// checkpoints at 1000 pages and holds every write meanwhile (300-700 ms on a Pi's SD card);
// run this every few seconds so that one has little left to copy. It cannot replace it:
// under steady writes only the writer's checkpoint completes and lets the wal start over.
func (s *Store) Checkpoint(ctx context.Context) error {
	_, err := s.ck.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
	return err
}

// Optimize lets SQLite refresh the planner statistics it needs and empties the
// wal, which busy readers can keep from going back to the start. Run it daily.
// The TRUNCATE checkpoint waits for readers; on the writer every write waited
// with it (9.9 s behind one long read), so it runs beside it with a short busy
// timeout, and a busy result is fine: tomorrow comes.
func (s *Store) Optimize(ctx context.Context) error {
	if _, err := s.w.ExecContext(ctx, "PRAGMA optimize"); err != nil {
		return err
	}
	c, err := s.ck.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	defer c.ExecContext(context.WithoutCancel(ctx), "PRAGMA busy_timeout = 10000")
	if _, err := c.ExecContext(ctx, "PRAGMA busy_timeout = 100"); err != nil {
		return err
	}
	var busy, logPages, done int
	if err := c.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logPages, &done); err != nil {
		return err
	}
	if busy != 0 {
		slog.Info("wal not truncated, a reader was busy")
	}
	return nil
}

// DB is the writer connection, for tests that check or set rows by hand.
func (s *Store) DB() *sql.DB { return s.w }

func (s *Store) Tx(ctx context.Context, f func(store.Store) error) error {
	if s.tx != nil {
		return f(s)
	}
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op after commit; also covers a panic in f
	if err := f(&Store{w: s.w, r: s.r, tx: tx, path: s.path, ids: s.ids}); err != nil {
		return err
	}
	return tx.Commit()
}

// atomic runs f in the current transaction or in a new one.
func (s *Store) atomic(ctx context.Context, f func(s *Store) error) error {
	return s.Tx(ctx, func(tx store.Store) error { return f(tx.(*Store)) })
}

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// rd reads committed data, or the transaction's own writes inside Tx.
func (s *Store) rd() querier {
	if s.tx != nil {
		return s.tx
	}
	return s.r
}

func (s *Store) wr() querier {
	if s.tx != nil {
		return s.tx
	}
	return s.w
}

func (s *Store) Workspaces() store.WorkspaceStore { return workspaces{s} }
func (s *Store) Users() store.UserStore           { return users{s} }
func (s *Store) Sessions() store.SessionStore     { return sessions{s} }
func (s *Store) Invites() store.InviteStore       { return invites{s} }
func (s *Store) Settings() store.SettingStore     { return settings{s} }
func (s *Store) Channels() store.ChannelStore     { return channels{s} }
func (s *Store) Messages() store.MessageStore     { return messages{s} }
func (s *Store) Files() store.FileStore           { return files{s} }
func (s *Store) Notify() store.NotifyStore        { return notify{s} }
func (s *Store) Keys() store.KeyStore             { return keys{s} }
func (s *Store) Reminders() store.ReminderStore   { return reminders{s} }
func (s *Store) Privacy() store.PrivacyStore      { return privacy{s} }
func (s *Store) Reports() store.ReportStore       { return reports{s} }
func (s *Store) SQL() store.Querier               { return rawSQL{s} }

// rawSQL writes through the writer and reads through a reader, like the store.
type rawSQL struct{ s *Store }

func (q rawSQL) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return q.s.wr().ExecContext(ctx, query, args...)
}

func (q rawSQL) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return q.s.rd().QueryContext(ctx, query, args...)
}

func (q rawSQL) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return q.s.rd().QueryRowContext(ctx, query, args...)
}

// fail turns driver errors into store errors.
func fail(err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return store.ErrNotFound
	case errors.Is(err, sqlite3.CONSTRAINT_UNIQUE):
		return fmt.Errorf("%w: %w", store.ErrConflict, err)
	}
	return err
}

// one returns ErrNotFound when an update or delete touched no row.
func one(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// changed reports if a write touched a row.
func changed(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// list is a json array for "IN (SELECT value FROM json_each(?))".
func list(ids []int64) string {
	if ids == nil {
		ids = []int64{}
	}
	b, _ := json.Marshal(ids)
	return string(b)
}

// query runs a select and scans every row with scan. No rows is an empty
// slice, not nil: lists go to clients as [] and never as null.
func query[T any](ctx context.Context, q querier, scan func(*sql.Rows) (T, error), sqlText string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func scanInt(r *sql.Rows) (int64, error) {
	var v int64
	return v, r.Scan(&v)
}

func scanString(r *sql.Rows) (string, error) {
	var v string
	return v, r.Scan(&v)
}

// uuids are stored as 16 bytes; the handler gives the canonical text form.
func uuidBytes(s string) []byte {
	b, _ := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	return b
}

func uuidText(b []byte) string {
	h := hex.EncodeToString(b)
	if len(h) != 32 {
		return h
	}
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
