package file

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"

	"github.com/budgiechat/budgiechat/store"
)

var (
	ErrQuota = store.ErrQuota
	errGone  = errors.New("upload was cleaned up")
	// ErrBadFiles: a file id is not a ready, unused upload of this user.
	ErrBadFiles = errors.New("file_ids must be your own uploads that are not used yet")
)

// An upload is two short transactions. Reserve takes the bytes from the quota
// and opens an uploading row; confirm makes it ready with its real size, gives
// the rest of the reservation back and moves the file in place.
func confirm(ctx context.Context, st store.Store, d Disk, ws, id, reserved, size int64) error {
	moved := false
	err := st.Tx(ctx, func(tx store.Store) error {
		if err := tx.Files().Ready(ctx, ws, id, reserved, size, Key(id)); err != nil {
			return err
		}
		if err := d.move(id); err != nil {
			return err
		}
		moved = true
		return nil
	})
	// the stored file is ours only if move worked; when move refused a taken id,
	// the file there belongs to another copy of the database
	if err != nil && moved {
		os.Remove(d.path(Key(id)))
	}
	if errors.Is(err, store.ErrNotFound) {
		return errGone
	}
	if err == nil {
		d.syncDir(id)
	}
	return err
}

// Save stores small data that is already in memory, like an avatar, as a ready
// file, inside the quota.
func Save(ctx context.Context, st store.Store, d Disk, ws, user int64, kind, name, mime string, data []byte, quota int64) (int64, error) {
	size := int64(len(data))
	id, err := st.Files().Reserve(ctx, ws, user, kind, name, mime, size, quota)
	if err != nil {
		return 0, err
	}
	if _, err = d.writeTmp(id, bytes.NewReader(data)); err == nil {
		err = confirm(ctx, st, d, ws, id, size, size)
	}
	if err != nil {
		os.Remove(d.tmp(id))                                        // confirm removed the stored file if it was ours
		st.Files().Cancel(context.WithoutCancel(ctx), ws, id, size) // if this fails too, cleanup does it
		return 0, err
	}
	return id, nil
}

// Attach links uploads to a message inside its transaction: all of them or none.
func Attach(ctx context.Context, tx store.Store, userID, messageID int64, ids []int64) error {
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	if len(ids) == 0 {
		return nil
	}
	n, err := tx.Files().Attach(ctx, userID, messageID, ids)
	if err == nil && n != len(ids) {
		err = ErrBadFiles
	}
	return err
}
