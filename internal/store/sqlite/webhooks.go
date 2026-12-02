package sqlite

import (
	"context"
	"database/sql"

	"github.com/budgiechat/budgiechat/model"
)

// the name is the bot user's, so it stays on old messages
const hookCols = `w.id, w.workspace_id, w.channel_id, w.user_id, u.display_name, w.secret, c.archived_at IS NOT NULL,
	w.created_by, w.created_at
	FROM webhooks w JOIN users u ON u.id = w.user_id JOIN channels c ON c.id = w.channel_id`

func scanHook(r *sql.Rows) (model.Webhook, error) {
	var h model.Webhook
	return h, r.Scan(&h.ID, &h.WorkspaceID, &h.ChannelID, &h.UserID, &h.Name, &h.Secret, &h.Paused, &h.CreatedBy, &h.CreatedAt)
}

func (s channels) CreateHook(ctx context.Context, ws, channelID int64, name string, tokenHash []byte, secret *string, by int64) (model.Webhook, error) {
	var h model.Webhook
	err := s.atomic(ctx, func(s *Store) error {
		// no password, and the email is no address, so nobody logs in as it
		user := s.newID()
		if _, err := s.wr().ExecContext(ctx, `INSERT INTO users (id, workspace_id, email, display_name, password_hash, role, bot)
			VALUES (?, ?, 'webhook:' || lower(hex(randomblob(8))), ?, '', 'member', 1)`, user, ws, name); err != nil {
			return err
		}
		if _, err := s.wr().ExecContext(ctx, `INSERT INTO webhooks (id, workspace_id, channel_id, user_id, token_hash, secret, created_by)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, s.newID(), ws, channelID, user, tokenHash, secret, by); err != nil {
			return err
		}
		var err error
		h, err = channels{s}.Hook(ctx, tokenHash)
		return err
	})
	return h, fail(err)
}

func (s channels) Hook(ctx context.Context, tokenHash []byte) (model.Webhook, error) {
	list, err := query(ctx, s.rd(), scanHook, "SELECT "+hookCols+" WHERE w.token_hash = ?", tokenHash)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return model.Webhook{}, fail(err)
	}
	return list[0], nil
}

func (s channels) Hooks(ctx context.Context, ws int64) ([]model.Webhook, error) {
	return query(ctx, s.rd(), scanHook, "SELECT "+hookCols+" WHERE w.workspace_id = ? ORDER BY w.id", ws)
}

func (s channels) SetHookToken(ctx context.Context, ws, id int64, tokenHash []byte) error {
	err := one(s.wr().ExecContext(ctx, "UPDATE webhooks SET token_hash = ? WHERE id = ? AND workspace_id = ?", tokenHash, id, ws))
	return fail(err)
}

func (s channels) UpdateHook(ctx context.Context, ws, id, channelID int64, name string, secret *string) error {
	return fail(s.atomic(ctx, func(s *Store) error {
		var user int64
		err := s.wr().QueryRowContext(ctx, `UPDATE webhooks SET channel_id = ?, secret = ? WHERE id = ? AND workspace_id = ?
			RETURNING user_id`, channelID, secret, id, ws).Scan(&user)
		if err != nil {
			return err
		}
		_, err = s.wr().ExecContext(ctx, "UPDATE users SET display_name = ? WHERE id = ?", name, user)
		return err
	}))
}

func (s channels) DeleteHook(ctx context.Context, ws, id int64) error {
	return one(s.wr().ExecContext(ctx, "DELETE FROM webhooks WHERE id = ? AND workspace_id = ?", id, ws))
}
