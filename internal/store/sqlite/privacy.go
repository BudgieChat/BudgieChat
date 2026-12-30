package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

type privacy struct{ *Store }

// deletedName is what old mentions and dms of a deleted account show.
const deletedName = "Deleted user"

const erasureCols = "id, workspace_id, user_id, by_self, total, done, error, attempts, next_at, created_at, finished_at"

func scanErasure(r *sql.Rows) (model.Erasure, error) {
	var e model.Erasure
	return e, r.Scan(&e.ID, &e.WS, &e.UserID, &e.BySelf, &e.Total, &e.Done, &e.Error, &e.Attempts, &e.NextAt, &e.CreatedAt, &e.FinishedAt)
}

func (s privacy) Footprint(ctx context.Context, ws, userID int64) (model.Footprint, error) {
	var f model.Footprint
	err := s.rd().QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM messages WHERE user_id = ?2 AND workspace_id = ?1 AND deleted_at IS NULL AND call IS NULL),
		count(*), coalesce(sum(size), 0), (SELECT count(*) FROM webhooks WHERE created_by = ?2 AND workspace_id = ?1) FROM files WHERE uploader_id = ?2 AND workspace_id = ?1 AND state = 'ready'`,
		ws, userID).Scan(&f.Messages, &f.Files, &f.Bytes, &f.Webhooks)
	return f, err
}

func (s privacy) CloseAccount(ctx context.Context, ws, userID int64, bySelf bool, total int, now time.Time) (model.Erasure, bool, error) {
	var e model.Erasure
	var created bool
	err := s.atomic(ctx, func(s *Store) error {
		var email string
		var admin, deleted, others bool
		err := s.wr().QueryRowContext(ctx, `SELECT email, role = 'admin' AND deactivated_at IS NULL, deleted_at IS NOT NULL,
			EXISTS (SELECT 1 FROM users o WHERE o.workspace_id = ?1 AND o.id <> ?2 AND o.role = 'admin' AND o.deactivated_at IS NULL)
			FROM users WHERE id = ?2 AND workspace_id = ?1 AND NOT bot`, ws, userID).Scan(&email, &admin, &deleted, &others)
		if err != nil {
			return fail(err)
		}
		if deleted {
			e, err = oneErasure(ctx, s.wr(), "SELECT "+erasureCols+" FROM erasures WHERE user_id = ?", userID)
			return err
		}
		if admin && !others {
			return store.ErrLastAdmin
		}
		// the email index needs a value of its own; without an @ no invite and no login has it
		_, err = s.wr().ExecContext(ctx, `UPDATE users SET email = ?, display_name = ?, password_hash = '', role = 'member', nick = NULL,
			title = NULL, avatar_file_id = NULL, dnd_since = NULL, dnd_until = NULL, dnd_mode = '', reset_hash = NULL, reset_until = NULL,
			reset_by = NULL, deactivated_at = coalesce(deactivated_at, ?), deleted_at = ? WHERE id = ?`,
			fmt.Sprintf("deleted-%d", userID), deletedName, now, now, userID)
		if err != nil {
			return err
		}
		if _, err := s.wr().ExecContext(ctx, "DELETE FROM invites WHERE workspace_id = ? AND lower(email) = lower(?)", ws, email); err != nil {
			return err
		}
		for _, q := range []string{
			"DELETE FROM sessions WHERE user_id = ?",
			"DELETE FROM notify_jobs WHERE user_id = ?",
			"DELETE FROM user_keys WHERE user_id = ?",
			"DELETE FROM reminders WHERE user_id = ?",
			"DELETE FROM exports WHERE user_id = ?",
			"DELETE FROM invites WHERE created_by = ? AND used_at IS NULL",
			"UPDATE users SET reset_hash = NULL, reset_until = NULL, reset_by = NULL WHERE reset_by = ?",
			"DELETE FROM reports WHERE user_id = ?",
			// what they reported about others stays, without them
			"UPDATE reports SET reporter_id = NULL, note = '' WHERE reporter_id = ?",
		} {
			if _, err := s.wr().ExecContext(ctx, q, userID); err != nil {
				return err
			}
		}
		created = true
		e, err = oneErasure(ctx, s.wr(), `INSERT INTO erasures (id, workspace_id, user_id, by_self, total, next_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING `+erasureCols, s.newID(), ws, userID, bySelf, total, now, now)
		return err
	})
	return e, created && err == nil, err
}

func oneErasure(ctx context.Context, q querier, sqlText string, args ...any) (model.Erasure, error) {
	list, err := query(ctx, q, scanErasure, sqlText, args...)
	if err == nil && len(list) == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		return model.Erasure{}, err
	}
	return list[0], nil
}

const exportCols = "user_id, workspace_id, state, file, size, attempts, requested_at, expires_at"

func scanExport(r *sql.Rows) (model.Export, error) {
	var e model.Export
	return e, r.Scan(&e.UserID, &e.WS, &e.State, &e.File, &e.Size, &e.Attempts, &e.RequestedAt, &e.ExpiresAt)
}

func (s privacy) Export(ctx context.Context, userID int64) (model.Export, error) {
	list, err := query(ctx, s.rd(), scanExport, "SELECT "+exportCols+" FROM exports WHERE user_id = ?", userID)
	if err == nil && len(list) == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		return model.Export{}, err
	}
	return list[0], nil
}

func (s privacy) StartExport(ctx context.Context, ws, userID int64, file string, now time.Time) error {
	_, err := s.wr().ExecContext(ctx, `INSERT OR REPLACE INTO exports (user_id, workspace_id, state, file, next_at, requested_at)
		VALUES (?, ?, 'preparing', ?, ?, ?)`, userID, ws, file, now, now)
	return err
}

func (s privacy) DueExports(ctx context.Context, now time.Time) ([]model.Export, error) {
	return query(ctx, s.rd(), scanExport, "SELECT "+exportCols+" FROM exports WHERE state = 'preparing' AND next_at <= ? ORDER BY requested_at", now)
}

const makingExport = " WHERE user_id = ? AND file = ? AND state = 'preparing'"

func (s privacy) ExportReady(ctx context.Context, userID int64, file string, size int64, expires time.Time) error {
	return one(s.wr().ExecContext(ctx, "UPDATE exports SET state = 'ready', size = ?, expires_at = ?"+makingExport, size, expires, userID, file))
}

func (s privacy) ExportLater(ctx context.Context, userID int64, file string, next time.Time) error {
	return one(s.wr().ExecContext(ctx, "UPDATE exports SET attempts = attempts + 1, next_at = ?"+makingExport, next, userID, file))
}

func (s privacy) ExportFailed(ctx context.Context, userID int64, file string, expires time.Time) error {
	return one(s.wr().ExecContext(ctx, "UPDATE exports SET state = 'failed', expires_at = ?"+makingExport, expires, userID, file))
}

func (s privacy) DropExports(ctx context.Context, now time.Time) ([]string, error) {
	var keep []string
	err := s.atomic(ctx, func(s *Store) error {
		if _, err := s.wr().ExecContext(ctx, "DELETE FROM exports WHERE expires_at <= ?", now); err != nil {
			return err
		}
		var err error
		keep, err = query(ctx, s.wr(), scanString, "SELECT file FROM exports")
		return err
	})
	return keep, err
}

// readable is a channel the user of ?2 can read, for a row with a channel_id.
const readable = `EXISTS (SELECT 1 FROM channels c WHERE c.id = m.channel_id AND (c.kind = 'public'
	OR EXISTS (SELECT 1 FROM channel_members cm WHERE cm.channel_id = c.id AND cm.user_id = ?2)))`

// OwnMessages streams, so a long history never sits in memory.
func (s privacy) OwnMessages(ctx context.Context, ws, userID int64, f func(model.OwnMessage) error) error {
	rows, err := s.rd().QueryContext(ctx, `SELECT m.id, m.channel_id, m.parent_id, m.created_at, m.edited_at, m.body, m.e2e FROM messages m
		WHERE m.workspace_id = ?1 AND m.user_id = ?2 AND m.deleted_at IS NULL AND m.call IS NULL AND `+readable+` ORDER BY m.id`, ws, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m model.OwnMessage
		var e2e *string
		if err := rows.Scan(&m.ID, &m.ChannelID, &m.ThreadID, &m.CreatedAt, &m.EditedAt, &m.Body, &e2e); err != nil {
			return err
		}
		if e2e != nil {
			m.E2E = []byte(*e2e)
		}
		if err := f(m); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s privacy) OwnFiles(ctx context.Context, ws, userID int64) ([]model.OwnFile, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.OwnFile, error) {
		var f model.OwnFile
		return f, r.Scan(&f.ID, &f.WS, &f.Storage, &f.Key, &f.Size, &f.MessageID, &f.Name, &f.CreatedAt)
	}, `SELECT f.id, f.workspace_id, f.storage, f.storage_key, f.size, f.message_id, f.name, f.created_at
		FROM files f LEFT JOIN messages m ON m.id = f.message_id
		WHERE f.workspace_id = ?1 AND f.uploader_id = ?2 AND f.state = 'ready' AND (f.message_id IS NULL OR `+readable+`) ORDER BY f.id`, ws, userID)
}

func (s privacy) OwnReactions(ctx context.Context, ws, userID int64) ([]model.OwnReaction, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.OwnReaction, error) {
		var x model.OwnReaction
		return x, r.Scan(&x.MessageID, &x.Emoji, &x.CreatedAt)
	}, `SELECT r.message_id, r.emoji, r.created_at FROM reactions r JOIN messages m ON m.id = r.message_id
		WHERE m.workspace_id = ?1 AND r.user_id = ?2 AND `+readable+` ORDER BY r.message_id`, ws, userID)
}

func (s privacy) OwnSessions(ctx context.Context, userID int64) ([]model.OwnSession, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.OwnSession, error) {
		var x model.OwnSession
		return x, r.Scan(&x.Platform, &x.DeviceName, &x.CreatedAt, &x.LastSeenAt)
	}, "SELECT platform, device_name, created_at, last_seen_at FROM sessions WHERE user_id = ? ORDER BY id", userID)
}

func (s privacy) UserCreated(ctx context.Context, userID int64) (time.Time, error) {
	var t time.Time
	err := s.rd().QueryRowContext(ctx, "SELECT created_at FROM users WHERE id = ?", userID).Scan(&t)
	return t, fail(err)
}

type reports struct{ *Store }

func (s reports) Create(ctx context.Context, r model.Report) (int64, bool, error) {
	var id int64
	var created bool
	err := s.atomic(ctx, func(s *Store) error {
		var err error
		created, err = changed(s.wr().ExecContext(ctx, `INSERT INTO reports (id, workspace_id, user_id, reporter_id, message_id, reason, note, text, sealed, files, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, s.newID(), r.WS, r.UserID, r.ReporterID, r.MessageID, r.Reason, r.Note,
			r.Text, r.Sealed, r.Files, r.CreatedAt))
		if err != nil || !created {
			return err
		}
		return s.wr().QueryRowContext(ctx, "SELECT last_insert_rowid()").Scan(&id)
	})
	return id, created, err
}

func (s reports) list(ctx context.Context, where string, args ...any) ([]model.Report, error) {
	return query(ctx, s.rd(), func(q *sql.Rows) (model.Report, error) {
		var r model.Report
		return r, q.Scan(&r.ID, &r.WS, &r.UserID, &r.ReporterID, &r.MessageID, &r.Reason, &r.Note, &r.Text, &r.Sealed, &r.Files,
			&r.CreatedAt, &r.ClosedAt, &r.ClosedBy, &r.ChannelKind, &r.ChannelName, &r.Deleted)
	}, `SELECT r.id, r.workspace_id, r.user_id, r.reporter_id, r.message_id, r.reason, r.note, r.text, r.sealed, r.files,
		r.created_at, r.closed_at, r.closed_by, c.kind, c.name, m.deleted_at IS NOT NULL
		FROM reports r LEFT JOIN messages m ON m.id = r.message_id LEFT JOIN channels c ON c.id = m.channel_id
		WHERE r.workspace_id = ? AND r.user_id <> ? AND `+where, args...)
}

func (s reports) List(ctx context.Context, ws, admin int64, closed bool) ([]model.Report, error) {
	return s.list(ctx, "(r.closed_at IS NOT NULL) = ? ORDER BY r.id DESC LIMIT 200", ws, admin, closed)
}

func (s reports) Get(ctx context.Context, ws, admin, id int64) (model.Report, error) {
	list, err := s.list(ctx, "r.id = ?", ws, admin, id)
	if err == nil && len(list) == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		return model.Report{}, err
	}
	return list[0], nil
}

func (s reports) Close(ctx context.Context, ws, admin, id int64, now time.Time) error {
	return one(s.wr().ExecContext(ctx, "UPDATE reports SET closed_at = coalesce(closed_at, ?), closed_by = coalesce(closed_by, ?) WHERE id = ? AND workspace_id = ? AND user_id <> ?",
		now, admin, id, ws, admin))
}

func (s reports) Admins(ctx context.Context, ws, except int64) ([]int64, error) {
	return query(ctx, s.rd(), scanInt, `SELECT id FROM users WHERE workspace_id = ? AND id <> ? AND role = 'admin' AND deactivated_at IS NULL AND NOT bot
		ORDER BY id`, ws, except)
}

func (s reports) DropClosed(ctx context.Context, before time.Time) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM reports WHERE closed_at < ?", before)
	return err
}
