package sqlite

import (
	"context"

	"github.com/budgiechat/budgiechat/model"
)

type privacy struct{ *Store }

func (s privacy) Footprint(ctx context.Context, ws, userID int64) (model.Footprint, error) {
	var f model.Footprint
	err := s.rd().QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM messages WHERE user_id = ?2 AND workspace_id = ?1 AND deleted_at IS NULL AND call IS NULL),
		count(*), coalesce(sum(size), 0), (SELECT count(*) FROM webhooks WHERE created_by = ?2 AND workspace_id = ?1) FROM files WHERE uploader_id = ?2 AND workspace_id = ?1 AND state = 'ready'`,
		ws, userID).Scan(&f.Messages, &f.Files, &f.Bytes, &f.Webhooks)
	return f, err
}

type reports struct{ *Store }

func (s reports) Admins(ctx context.Context, ws, except int64) ([]int64, error) {
	return query(ctx, s.rd(), scanInt, `SELECT id FROM users WHERE workspace_id = ? AND id <> ? AND role = 'admin' AND deactivated_at IS NULL AND NOT bot
		ORDER BY id`, ws, except)
}
