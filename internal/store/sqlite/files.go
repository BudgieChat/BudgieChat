package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

type files struct{ *Store }

// Reserve runs on the one writer, so two uploads at the edge of the quota
// cannot both get in.
func (s files) Reserve(ctx context.Context, ws, userID int64, kind, name, mime string, size, quota int64) (int64, error) {
	var id int64
	err := s.atomic(ctx, func(s *Store) error {
		ok, err := changed(s.wr().ExecContext(ctx, `UPDATE workspaces SET storage_used = storage_used + ?2
			WHERE id = ?1 AND (?3 = 0 OR storage_used + ?2 <= ?3)`, ws, size, quota))
		if err != nil {
			return err
		}
		if !ok {
			return store.ErrQuota
		}
		return s.wr().QueryRowContext(ctx, `INSERT INTO files (workspace_id, uploader_id, kind, state, name, mime, size, storage_key)
			VALUES (?, ?, ?, 'uploading', ?, ?, ?, '') RETURNING id`, ws, userID, kind, name, mime, size).Scan(&id)
	})
	return id, err
}

func (s files) Ready(ctx context.Context, ws, id, reserved, size int64, key string) error {
	return s.atomic(ctx, func(s *Store) error {
		err := one(s.wr().ExecContext(ctx, `UPDATE files SET state = 'ready', size = ?, storage_key = ?
			WHERE id = ? AND state = 'uploading'`, size, key, id))
		if err != nil {
			return err
		}
		_, err = s.wr().ExecContext(ctx, "UPDATE workspaces SET storage_used = storage_used - ? WHERE id = ?", reserved-size, ws)
		return err
	})
}

func (s files) Cancel(ctx context.Context, ws, id, reserved int64) error {
	return s.atomic(ctx, func(s *Store) error {
		ok, err := changed(s.wr().ExecContext(ctx, "DELETE FROM files WHERE id = ? AND state = 'uploading'", id))
		if err != nil || !ok {
			return err
		}
		_, err = s.wr().ExecContext(ctx, "UPDATE workspaces SET storage_used = storage_used - ? WHERE id = ?", reserved, ws)
		return err
	})
}

func (s files) Attach(ctx context.Context, userID, messageID int64, ids []int64) (int, error) {
	res, err := s.wr().ExecContext(ctx, `UPDATE files SET message_id = ? WHERE id IN (SELECT value FROM json_each(?))
		AND uploader_id = ? AND kind = 'attachment' AND state = 'ready' AND message_id IS NULL`, messageID, list(ids), userID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func (s files) Free(ctx context.Context, id int64) ([]int64, error) {
	return s.free(ctx, "id = ?", id)
}

func (s files) FreeForMessage(ctx context.Context, messageID int64) ([]int64, error) {
	return s.free(ctx, "message_id = ?", messageID)
}

func (s files) FreeStale(ctx context.Context, uploadingBefore, unattachedBefore time.Time) ([]int64, error) {
	return s.free(ctx, `(state = 'uploading' AND created_at < ?)
		OR (kind = 'attachment' AND message_id IS NULL AND created_at < ?)`, uploadingBefore, unattachedBefore)
}

// free deletes rows and gives their bytes back to their workspaces.
func (s files) free(ctx context.Context, where string, args ...any) ([]int64, error) {
	type freed struct{ id, ws, size int64 }
	var gone []freed
	err := s.atomic(ctx, func(s *Store) error {
		var err error
		gone, err = query(ctx, s.wr(), func(r *sql.Rows) (freed, error) {
			var f freed
			return f, r.Scan(&f.id, &f.ws, &f.size)
		}, "DELETE FROM files WHERE "+where+" RETURNING id, workspace_id, size", args...)
		if err != nil {
			return err
		}
		perWS := map[int64]int64{}
		for _, f := range gone {
			perWS[f.ws] += f.size
		}
		for ws, size := range perWS {
			if _, err := s.wr().ExecContext(ctx, "UPDATE workspaces SET storage_used = storage_used - ? WHERE id = ?", size, ws); err != nil {
				return err
			}
		}
		return nil
	})
	ids := make([]int64, len(gone))
	for i, f := range gone {
		ids[i] = f.id
	}
	slices.Sort(ids)
	return ids, err
}

func (s files) Reconcile(ctx context.Context) (int64, error) {
	_, err := s.wr().ExecContext(ctx, `UPDATE workspaces SET storage_used = coalesce(
		(SELECT sum(size) FROM files WHERE files.workspace_id = workspaces.id), 0)
		WHERE storage_used <> coalesce((SELECT sum(size) FROM files WHERE files.workspace_id = workspaces.id), 0)`)
	if err != nil {
		return 0, err
	}
	var ready int64
	err = s.rd().QueryRowContext(ctx, "SELECT coalesce(sum(size), 0) FROM files WHERE state = 'ready'").Scan(&ready)
	return ready, err
}

func (s files) Known(ctx context.Context, ids []int64) ([]int64, error) {
	return query(ctx, s.rd(), scanInt, "SELECT id FROM files WHERE id IN (SELECT value FROM json_each(?))", list(ids))
}

func (s files) SkipIDs(ctx context.Context, top int64) error {
	return s.atomic(ctx, func(s *Store) error {
		res, err := s.wr().ExecContext(ctx, "UPDATE sqlite_sequence SET seq = max(seq, ?) WHERE name = 'files'", top)
		if err != nil {
			return err
		}
		// no sequence row before the first file
		if n, _ := res.RowsAffected(); n == 0 {
			_, err = s.wr().ExecContext(ctx, "INSERT INTO sqlite_sequence (name, seq) VALUES ('files', ?)", top)
		}
		return err
	})
}

func (s files) Meta(ctx context.Context, ws, id int64) (model.FileMeta, error) {
	var f model.FileMeta
	err := s.rd().QueryRowContext(ctx, `SELECT f.name, f.mime, f.kind, f.uploader_id, m.channel_id, f.created_at
		FROM files f LEFT JOIN messages m ON m.id = f.message_id
		WHERE f.id = ? AND f.workspace_id = ? AND f.state = 'ready'`, id, ws).
		Scan(&f.Name, &f.Mime, &f.Kind, &f.UploaderID, &f.ChannelID, &f.CreatedAt)
	return f, fail(err)
}
