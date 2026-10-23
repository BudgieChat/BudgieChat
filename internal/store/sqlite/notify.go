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
		return x, r.Scan(&x.UserID, &x.Deactivated, &x.Muted, &x.DNDUntil, &x.NotifyLevel, &x.Follows, &x.Mentioned, &dm)
	}, `SELECT m.user_id, u.deactivated_at IS NOT NULL, m.muted, u.dnd_until, m.notify_level,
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
	}
	rows := make([]row, len(jobs))
	for i, j := range jobs {
		rows[i] = row{j.UserID, j.ChannelID, j.RootID, j.MessageID, j.RunAt.UnixMilli()}
	}
	b, _ := json.Marshal(rows)
	// "WHERE true" keeps the parser from reading ON CONFLICT as a join
	_, err := s.wr().ExecContext(ctx, `INSERT INTO notify_jobs (user_id, channel_id, root_id, last_message_id, run_at)
		SELECT value->>'U', value->>'C', value->>'R', value->>'M', value->>'T' FROM json_each(?1) WHERE true
		ON CONFLICT (user_id, channel_id, root_id) DO UPDATE SET
			last_message_id = max(last_message_id, excluded.last_message_id),
			msg_count = CASE WHEN state = 'pushed' THEN 1 ELSE msg_count + 1 END,
			run_at = CASE WHEN state = 'pushed' THEN excluded.run_at ELSE run_at END,
			created_at = CASE WHEN state = 'pushed' THEN ?2 ELSE created_at END,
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
		return j, r.Scan(&j.UserID, &j.ChannelID, &j.RootID, &j.MessageID, &j.Count, &j.CreatedAt, &j.WS,
			&j.Read, &j.Deleted, &j.Deactivated, &j.DNDUntil, &j.DM, &j.Encrypted, &j.ChannelName, &j.SenderName, &j.Body)
	}, `SELECT j.user_id, j.channel_id, j.root_id, j.last_message_id, j.msg_count, j.created_at, u.workspace_id,
		cm.user_id IS NULL OR coalesce(CASE WHEN j.root_id = 0 THEN msg.seq <= cm.last_read_seq ELSE j.last_message_id <= tf.last_read_id END, 1),
		msg.deleted_at IS NOT NULL, u.deactivated_at IS NOT NULL, u.dnd_until,
		c.kind = 'dm', msg.e2e IS NOT NULL, coalesce(c.name, ''), s.display_name, msg.body
		FROM notify_jobs j
		JOIN users u ON u.id = j.user_id
		JOIN messages msg ON msg.id = j.last_message_id
		JOIN users s ON s.id = msg.user_id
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

func (s notify) DropPending(ctx context.Context, userID, channelID int64) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM notify_jobs WHERE user_id = ? AND channel_id = ? AND state = 'pending'",
		userID, channelID)
	return err
}
