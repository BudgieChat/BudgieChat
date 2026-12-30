package file

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

var (
	ErrQuota = store.ErrQuota
	errGone  = errors.New("upload was cleaned up")
	// ErrBadFiles: a file id is not a ready, unused upload of this user.
	ErrBadFiles = errors.New("file_ids must be your own uploads that are not used yet")
)

// An upload is two short transactions around the bytes. Reserve takes them
// from the quota and opens an uploading row that says where they will be; the
// tmp file goes to its storage; Ready makes the row ready with its real size
// and gives the rest of the reservation back. A crash in between leaves an
// uploading row, and cleanup frees it and its bytes.
func reserve(ctx context.Context, st store.Store, stores Stores, ws, user int64, kind, name, mime string, size, quota int64) (model.StoredFile, Storage, error) {
	where, to, err := stores.New(ws)
	if err != nil {
		return model.StoredFile{}, nil, err
	}
	f, err := st.Files().Reserve(ctx, ws, user, kind, name, mime, size, quota, where,
		func(id int64) string { return to.NewKey(ws, id) })
	if errors.Is(err, store.ErrNotFound) {
		err = httpx.ErrSessionEnded // the account was deleted while the request ran
	}
	return f, to, err
}

func confirm(ctx context.Context, st store.Store, to Storage, tmp string, f model.StoredFile, reserved, size int64) error {
	// a failed Put stored nothing of ours: on disk a taken id belongs to
	// another copy of the database
	if err := to.Put(ctx, f.Key, tmp, size); err != nil {
		return err
	}
	err := st.Files().Ready(ctx, f.WS, f.ID, reserved, size)
	if err != nil {
		to.Delete(context.WithoutCancel(ctx), f.Key)
	}
	if errors.Is(err, store.ErrNotFound) {
		return errGone
	}
	return err
}

// Save stores small data that is already in memory, like an avatar, as a ready
// file, inside the quota.
func Save(ctx context.Context, st store.Store, stores Stores, ws, user int64, kind, name, mime string, data []byte, quota int64) (int64, error) {
	size := int64(len(data))
	f, to, err := reserve(ctx, st, stores, ws, user, kind, name, mime, size, quota)
	if err != nil {
		return 0, err
	}
	if _, err = stores.Disk.writeTmp(f.ID, bytes.NewReader(data)); err == nil {
		err = confirm(ctx, st, to, stores.Disk.tmp(f.ID), f, size, size)
	}
	stores.Disk.removeTmp(f.ID)
	if err != nil {
		st.Files().Cancel(context.WithoutCancel(ctx), ws, f.ID, size) // if this fails too, cleanup does it
		return 0, err
	}
	return f.ID, nil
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
