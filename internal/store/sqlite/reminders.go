package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

type reminders struct{ *Store }

const reminderCols = "id, message_id, remind_at, state, sent_at, done_at, created_at"

func scanReminder(r *sql.Rows) (model.Reminder, error) {
	var x model.Reminder
	return x, r.Scan(&x.ID, &x.MessageID, &x.RemindAt, &x.State, &x.SentAt, &x.DoneAt, &x.CreatedAt)
}

func (s reminders) Create(ctx context.Context, userID, messageID int64, at time.Time) (model.Reminder, error) {
	var list []model.Reminder
	err := s.atomic(ctx, func(s *Store) error {
		var err error
		list, err = query(ctx, s.wr(), scanReminder, `INSERT INTO reminders (id, user_id, message_id, remind_at)
			VALUES (?, ?, ?, ?) RETURNING `+reminderCols, s.newID(), userID, messageID, at)
		return err
	})
	if err != nil {
		return model.Reminder{}, fail(err)
	}
	return list[0], nil
}

func (s reminders) CountPending(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.rd().QueryRowContext(ctx, "SELECT count(*) FROM reminders WHERE user_id = ? AND state = 'pending'", userID).Scan(&n)
	return n, err
}

func (s reminders) List(ctx context.Context, userID int64, done bool) ([]model.Reminder, error) {
	if done {
		return query(ctx, s.rd(), scanReminder, "SELECT "+reminderCols+
			" FROM reminders WHERE user_id = ? AND state = 'done' ORDER BY done_at DESC, id DESC LIMIT 100", userID)
	}
	return query(ctx, s.rd(), scanReminder, "SELECT "+reminderCols+
		" FROM reminders WHERE user_id = ? AND state IN ('pending', 'sent') ORDER BY remind_at, id", userID)
}

func (s reminders) Done(ctx context.Context, userID, id int64, now time.Time) error {
	return one(s.wr().ExecContext(ctx, `UPDATE reminders SET state = 'done', done_at = ?
		WHERE id = ? AND user_id = ? AND state <> 'done'`, now, id, userID))
}

func (s reminders) Delete(ctx context.Context, userID, id int64) error {
	return one(s.wr().ExecContext(ctx, "DELETE FROM reminders WHERE id = ? AND user_id = ?", id, userID))
}

func (s reminders) Due(ctx context.Context, now time.Time, limit int) ([]model.DueReminder, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.DueReminder, error) {
		var x model.DueReminder
		return x, r.Scan(&x.ID, &x.UserID, &x.MessageID, &x.WS, &x.Deactivated)
	}, `SELECT r.id, r.user_id, r.message_id, u.workspace_id, u.deactivated_at IS NOT NULL
		FROM reminders r JOIN users u ON u.id = r.user_id
		WHERE r.state = 'pending' AND r.remind_at <= ? ORDER BY r.remind_at, r.id LIMIT ?`, now, limit)
}

func (s reminders) MarkSent(ctx context.Context, id int64, now time.Time) error {
	return one(s.wr().ExecContext(ctx, "UPDATE reminders SET state = 'sent', sent_at = ? WHERE id = ? AND state = 'pending'", now, id))
}

func (s reminders) Drop(ctx context.Context, id int64) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM reminders WHERE id = ? AND state = 'pending'", id)
	return err
}

func (s reminders) DropOld(ctx context.Context, before time.Time) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM reminders WHERE state <> 'pending' AND coalesce(done_at, sent_at) < ?", before)
	return err
}
