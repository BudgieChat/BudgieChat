package sqlite

import (
	"cmp"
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
func (s files) Reserve(ctx context.Context, ws, userID int64, kind, name, mime string, size, quota int64,
	storage string, newKey func(int64) string) (model.StoredFile, error) {
	f := model.StoredFile{WS: ws, Storage: storage, Size: size}
	err := s.atomic(ctx, func(s *Store) error {
		var live bool
		if err := s.wr().QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id = ? AND deleted_at IS NULL)", userID).Scan(&live); err != nil {
			return err
		}
		if !live {
			return store.ErrNotFound
		}
		ok, err := changed(s.wr().ExecContext(ctx, `UPDATE workspaces SET storage_used = storage_used + ?2
			WHERE id = ?1 AND (?3 = 0 OR storage_used + ?2 <= ?3)`, ws, size, quota))
		if err != nil {
			return err
		}
		if !ok {
			return store.ErrQuota
		}
		err = s.wr().QueryRowContext(ctx, `INSERT INTO files (id, workspace_id, uploader_id, kind, state, name, mime, size, storage, storage_key)
			VALUES (?, ?, ?, ?, 'uploading', ?, ?, ?, ?, '') RETURNING id`, s.newID(), ws, userID, kind, name, mime, size, storage).Scan(&f.ID)
		if err != nil {
			return err
		}
		f.Key = newKey(f.ID)
		_, err = s.wr().ExecContext(ctx, "UPDATE files SET storage_key = ? WHERE id = ?", f.Key, f.ID)
		return err
	})
	return f, err
}

func (s files) Ready(ctx context.Context, ws, id, reserved, size int64) error {
	return s.atomic(ctx, func(s *Store) error {
		err := one(s.wr().ExecContext(ctx, `UPDATE files SET state = 'ready', size = ?
			WHERE id = ? AND state = 'uploading'`, size, id))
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

func (s files) Free(ctx context.Context, id int64) ([]model.StoredFile, error) {
	return s.free(ctx, "id = ?", id)
}

func (s files) FreeForMessage(ctx context.Context, messageID int64) ([]model.StoredFile, error) {
	return s.free(ctx, "message_id = ?", messageID)
}

func (s files) FreeStale(ctx context.Context, uploadingBefore, unattachedBefore time.Time) ([]model.StoredFile, error) {
	return s.free(ctx, `(state = 'uploading' AND created_at < ?)
		OR (kind = 'attachment' AND message_id IS NULL AND created_at < ?)`, uploadingBefore, unattachedBefore)
}

func (s files) FreeForUser(ctx context.Context, ws, userID int64, limit int) ([]model.StoredFile, error) {
	return s.free(ctx, "id IN (SELECT id FROM files WHERE workspace_id = ? AND uploader_id = ? LIMIT ?)", ws, userID, limit)
}

// free deletes rows and gives their bytes back to their workspaces.
func (s files) free(ctx context.Context, where string, args ...any) ([]model.StoredFile, error) {
	var gone []model.StoredFile
	err := s.atomic(ctx, func(s *Store) error {
		var err error
		gone, err = query(ctx, s.wr(), scanStored, "DELETE FROM files WHERE "+where+" RETURNING "+storedCols, args...)
		if err != nil {
			return err
		}
		perWS := map[int64]int64{}
		for _, f := range gone {
			perWS[f.WS] += f.Size
		}
		for ws, size := range perWS {
			if _, err := s.wr().ExecContext(ctx, "UPDATE workspaces SET storage_used = storage_used - ? WHERE id = ?", size, ws); err != nil {
				return err
			}
		}
		return nil
	})
	slices.SortFunc(gone, func(a, b model.StoredFile) int { return cmp.Compare(a.ID, b.ID) })
	return gone, err
}

const storedCols = "id, workspace_id, storage, storage_key, size"

func scanStored(r *sql.Rows) (model.StoredFile, error) {
	var f model.StoredFile
	return f, r.Scan(&f.ID, &f.WS, &f.Storage, &f.Key, &f.Size)
}

func (s files) On(ctx context.Context, ws int64, storage string, after int64, limit int) ([]model.StoredFile, error) {
	return query(ctx, s.rd(), scanStored, "SELECT "+storedCols+` FROM files
		WHERE workspace_id = ? AND storage = ? AND state = 'ready' AND id > ? ORDER BY id LIMIT ?`, ws, storage, after, limit)
}

func (s files) Move(ctx context.Context, from model.StoredFile, storage, key string) error {
	return one(s.wr().ExecContext(ctx, "UPDATE files SET storage = ?, storage_key = ? WHERE id = ? AND storage = ? AND storage_key = ?",
		storage, key, from.ID, from.Storage, from.Key))
}

func (s files) Use(ctx context.Context, ws int64) ([]model.StorageUse, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.StorageUse, error) {
		var u model.StorageUse
		return u, r.Scan(&u.Storage, &u.Files, &u.Bytes)
	}, `SELECT storage, count(*), sum(size) FROM files WHERE workspace_id = ? AND state = 'ready' GROUP BY storage ORDER BY storage`, ws)
}

func (s files) Reconcile(ctx context.Context) (int64, error) {
	_, err := s.wr().ExecContext(ctx, `UPDATE workspaces SET storage_used = coalesce(
		(SELECT sum(size) FROM files WHERE files.workspace_id = workspaces.id), 0)
		WHERE storage_used <> coalesce((SELECT sum(size) FROM files WHERE files.workspace_id = workspaces.id), 0)`)
	if err != nil {
		return 0, err
	}
	var ready int64
	err = s.rd().QueryRowContext(ctx, "SELECT coalesce(sum(size), 0) FROM files WHERE state = 'ready' AND storage = 'disk'").Scan(&ready)
	return ready, err
}

func (s files) Known(ctx context.Context, ids []int64) ([]int64, error) {
	return query(ctx, s.rd(), scanInt, "SELECT id FROM files WHERE id IN (SELECT value FROM json_each(?)) AND storage = 'disk'", list(ids))
}

func (s files) Meta(ctx context.Context, ws, id int64) (model.FileMeta, error) {
	var f model.FileMeta
	err := s.rd().QueryRowContext(ctx, `SELECT f.name, f.mime, f.kind, f.uploader_id, m.channel_id, f.created_at,
		f.id, f.workspace_id, f.storage, f.storage_key, f.size
		FROM files f LEFT JOIN messages m ON m.id = f.message_id
		WHERE f.id = ? AND f.workspace_id = ? AND f.state = 'ready'`, id, ws).
		Scan(&f.Name, &f.Mime, &f.Kind, &f.UploaderID, &f.ChannelID, &f.CreatedAt, &f.ID, &f.WS, &f.Storage, &f.Key, &f.Size)
	return f, fail(err)
}
