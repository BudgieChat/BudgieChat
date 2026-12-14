package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

type notify struct{ *Store }

func (s notify) Recipients(ctx context.Context, channelID, messageID, rootID int64, only []int64) ([]model.Recipient, bool, error) {
	var onlyList any // null means everyone
	if only != nil {
		onlyList = list(only)
	}
	dm := false
	rs, err := query(ctx, s.rd(), func(r *sql.Rows) (model.Recipient, error) {
		var x model.Recipient
		var since, until *time.Time
		var mode string
		err := r.Scan(&x.UserID, &x.Deactivated, &x.Muted, &since, &until, &mode, &x.NotifyLevel, &x.Follows, &x.Mentioned, &dm)
		x.DND = model.NewDND(since, until, mode)
		return x, err
	}, `SELECT m.user_id, u.deactivated_at IS NOT NULL, m.muted, u.dnd_since, u.dnd_until, u.dnd_mode, m.notify_level,
		EXISTS (SELECT 1 FROM thread_follows f WHERE f.root_id = ?3 AND f.user_id = m.user_id),
		EXISTS (SELECT 1 FROM mentions mn WHERE mn.message_id = ?2 AND mn.user_id = m.user_id),
		c.kind = 'dm'
		FROM channel_members m JOIN users u ON u.id = m.user_id JOIN channels c ON c.id = m.channel_id
		WHERE m.channel_id = ?1 AND (?4 IS NULL OR m.user_id IN (SELECT value FROM json_each(?4)))`,
		channelID, messageID, rootID, onlyList)
	return rs, dm, err
}

// UpsertJobs sends the jobs as one json array: a big channel would pass
// SQLite's limit on bound parameters.
func (s notify) UpsertJobs(ctx context.Context, jobs []model.Job) error {
	if len(jobs) == 0 {
		return nil
	}
	type row struct {
		U, C, R, M int64
		T          int64 // run_at, unix ms
		Urgent     bool  `json:",omitempty"`
		Held       bool  `json:",omitempty"`
	}
	rows := make([]row, len(jobs))
	for i, j := range jobs {
		rows[i] = row{j.UserID, j.ChannelID, j.RootID, j.MessageID, j.RunAt.UnixMilli(), j.Urgent, j.Held}
	}
	b, _ := json.Marshal(rows)
	// "WHERE true" keeps the parser from reading ON CONFLICT as a join
	// a message on an open job brings its time closer if its own is sooner: the user
	// left the desk, so no wait for the old escalate time. An urgent one also ends
	// the hold, so it no longer waits for a dnd mode's break. A held message
	// on an urgent job does not become its push: only the urgent one goes through dnd
	_, err := s.wr().ExecContext(ctx, `INSERT INTO notify_jobs (user_id, channel_id, root_id, last_message_id, run_at, urgent, held)
		SELECT value->>'U', value->>'C', value->>'R', value->>'M', value->>'T',
			coalesce(value->>'Urgent', 0), coalesce(value->>'Held', 0) FROM json_each(?1) WHERE true
		ON CONFLICT (user_id, channel_id, root_id) DO UPDATE SET
			last_message_id = CASE WHEN state = 'pending' AND urgent AND excluded.held THEN last_message_id
				ELSE max(last_message_id, excluded.last_message_id) END,
			msg_count = CASE WHEN state = 'pushed' THEN 1 ELSE msg_count + 1 END,
			run_at = CASE WHEN state = 'pushed' THEN excluded.run_at ELSE min(run_at, excluded.run_at) END,
			created_at = CASE WHEN state = 'pushed' THEN ?2 ELSE created_at END,
			held = CASE WHEN state = 'pushed' THEN excluded.held
				ELSE (held OR excluded.held) AND NOT (urgent OR excluded.urgent) END,
			urgent = CASE WHEN state = 'pushed' THEN excluded.urgent ELSE urgent OR excluded.urgent END,
			state = 'pending', pushed_at = NULL`, string(b), time.Now())
	return err
}

func (s notify) Badge(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.rd().QueryRowContext(ctx, `SELECT
		coalesce((SELECT sum(c.last_seq - m.last_read_seq) FROM channel_members m JOIN channels c ON c.id = m.channel_id
			WHERE m.user_id = ?1 AND c.kind = 'dm' AND NOT m.muted), 0)
		+ (SELECT count(*) FROM mentions mn
			JOIN channel_members m ON m.channel_id = mn.channel_id AND m.user_id = mn.user_id
			JOIN channels c ON c.id = mn.channel_id
			WHERE mn.user_id = ?1 AND mn.seq IS NOT NULL AND mn.seq > m.last_read_seq AND c.kind <> 'dm' AND NOT m.muted)
		+ (SELECT count(*) FROM mentions mn
			JOIN thread_follows f ON f.root_id = mn.root_id AND f.user_id = mn.user_id
			JOIN channel_members m ON m.channel_id = mn.channel_id AND m.user_id = mn.user_id
			JOIN threads t ON t.root_id = mn.root_id
			WHERE mn.user_id = ?1 AND mn.root_id IS NOT NULL AND mn.message_id > f.last_read_id AND NOT m.muted
			AND t.last_reply_at > CAST(unixepoch('now', '-30 days') * 1000 AS INTEGER))`,
		userID).Scan(&n)
	return n, err
}

// Due reads the jobs whose time came. The caller handles them in the same
// transaction, so another worker cannot take them meanwhile.
func (s notify) Due(ctx context.Context, now time.Time, limit int) ([]model.DueJob, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.DueJob, error) {
		var j model.DueJob
		var since, until *time.Time
		var mode string
		err := r.Scan(&j.UserID, &j.ChannelID, &j.RootID, &j.MessageID, &j.Count, &j.CreatedAt, &j.WS,
			&j.Read, &j.Deleted, &j.Deactivated, &j.Urgent, &j.Held, &since, &until, &mode)
		j.DND = model.NewDND(since, until, mode)
		return j, err
	}, `SELECT j.user_id, j.channel_id, j.root_id, j.last_message_id, j.msg_count, j.created_at, u.workspace_id,
		cm.user_id IS NULL OR coalesce(CASE WHEN j.root_id = 0 THEN msg.seq <= cm.last_read_seq ELSE j.last_message_id <= tf.last_read_id END, 1),
		msg.deleted_at IS NOT NULL, u.deactivated_at IS NOT NULL, j.urgent, j.held, u.dnd_since, u.dnd_until, u.dnd_mode
		FROM notify_jobs j
		JOIN users u ON u.id = j.user_id
		JOIN messages msg ON msg.id = j.last_message_id
		JOIN channels c ON c.id = j.channel_id
		LEFT JOIN channel_members cm ON cm.channel_id = j.channel_id AND cm.user_id = j.user_id
		LEFT JOIN thread_follows tf ON tf.root_id = j.root_id AND tf.user_id = j.user_id
		WHERE j.state = 'pending' AND j.run_at <= ?
		ORDER BY j.run_at LIMIT ?`, now, limit)
}

func (s notify) Drop(ctx context.Context, k model.JobKey) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM notify_jobs WHERE user_id = ? AND channel_id = ? AND root_id = ?",
		k.UserID, k.ChannelID, k.RootID)
	return err
}

func (s notify) Delay(ctx context.Context, k model.JobKey, runAt time.Time) error {
	_, err := s.wr().ExecContext(ctx, "UPDATE notify_jobs SET run_at = ? WHERE user_id = ? AND channel_id = ? AND root_id = ?",
		runAt, k.UserID, k.ChannelID, k.RootID)
	return err
}

func (s notify) Hold(ctx context.Context, k model.JobKey, runAt time.Time) error {
	_, err := s.wr().ExecContext(ctx, "UPDATE notify_jobs SET run_at = ?, held = 1 WHERE user_id = ? AND channel_id = ? AND root_id = ?",
		runAt, k.UserID, k.ChannelID, k.RootID)
	return err
}

func (s notify) Release(ctx context.Context, userID int64, now time.Time) error {
	_, err := s.wr().ExecContext(ctx, "UPDATE notify_jobs SET run_at = ? WHERE user_id = ? AND held AND state = 'pending'",
		now, userID)
	return err
}

func (s notify) Pushed(ctx context.Context, k model.JobKey, at time.Time) error {
	_, err := s.wr().ExecContext(ctx, `UPDATE notify_jobs SET state = 'pushed', pushed_at = ?
		WHERE user_id = ? AND channel_id = ? AND root_id = ?`, at, k.UserID, k.ChannelID, k.RootID)
	return err
}

func (s notify) DropOld(ctx context.Context, ws int64, before time.Time) error {
	_, err := s.wr().ExecContext(ctx, `DELETE FROM notify_jobs WHERE state = 'pushed' AND created_at < ?
		AND user_id IN (SELECT id FROM users WHERE workspace_id = ?)`, before, ws)
	return err
}

func (s notify) DropForUser(ctx context.Context, userID int64) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM notify_jobs WHERE user_id = ?", userID)
	return err
}

// DropCallPending ends the pending jobs whose last message is a started call line.
// A job that also counted earlier messages moves back to them instead.
// ponytail: scans notify_jobs; it only holds jobs younger than notify.job_ttl_h
func (s notify) DropCallPending(ctx context.Context, channelID int64) error {
	return s.atomic(ctx, func(s *Store) error {
		started := `FROM notify_jobs WHERE channel_id = ?1 AND state = 'pending'
			AND (SELECT json_extract(call, '$.event') FROM messages WHERE id = last_message_id) = 'started'`
		ids, err := query(ctx, s.wr(), scanInt, "SELECT DISTINCT last_message_id "+started+" AND msg_count > 1", channelID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := moveJobsBack(ctx, s, id, channelID, nil); err != nil {
				return err
			}
		}
		_, err = s.wr().ExecContext(ctx, "DELETE "+started, channelID)
		return err
	})
}

func (s notify) DropPending(ctx context.Context, userID, channelID int64) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM notify_jobs WHERE user_id = ? AND channel_id = ? AND state = 'pending'",
		userID, channelID)
	return err
}
