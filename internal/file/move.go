package file

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// Move puts every ready file of the workspace into the storage to and points
// its row there; the old copy goes after the row moved. It can stop and run
// again any time: a file is always at the place its row names.
func Move(ctx context.Context, st store.Store, stores Stores, ws int64, to string, out io.Writer) (int, error) {
	from := map[string]string{"disk": "s3", "s3": "disk"}[to]
	if from == "" {
		return 0, fmt.Errorf("files can move to disk or s3, not %q", to)
	}
	dst, err := stores.For(ws, to)
	if err != nil {
		return 0, err
	}
	var src Storage // only asked for when there is a file to move
	var moved int
	var after int64
	for {
		list, err := st.Files().On(ctx, ws, from, after, 100)
		if err != nil || len(list) == 0 {
			return moved, err
		}
		if src == nil {
			if src, err = stores.For(ws, from); err != nil {
				return moved, err
			}
		}
		for _, f := range list {
			after = f.ID
			ok, err := moveOne(ctx, st, stores.Disk, src, dst, f, to)
			if err != nil {
				return moved, fmt.Errorf("file %d: %w", f.ID, err)
			}
			if ok {
				moved++
			}
		}
		fmt.Fprintf(out, "moved %d to %s so far\n", moved, to)
	}
}

// moveOne copies a file through a tmp file on disk, so both storages only do
// what an upload does. false: the file was gone, nothing moved.
func moveOne(ctx context.Context, st store.Store, d Disk, src, dst Storage, f model.StoredFile, to string) (bool, error) {
	rc, err := src.Open(ctx, f.Key)
	if errors.Is(err, fs.ErrNotExist) {
		slog.Warn("file is in the db but not in its storage, left where it is", "id", f.ID, "storage", f.Storage)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer d.removeTmp(f.ID)
	n, err := d.writeTmp(f.ID, rc)
	rc.Close()
	if err != nil {
		return false, err
	}
	if n != f.Size {
		return false, fmt.Errorf("%s gave %d bytes, the db says %d", f.Storage, n, f.Size)
	}
	key := dst.NewKey(f.WS, f.ID)
	if err := dst.Put(ctx, key, d.tmp(f.ID), n); err != nil {
		return false, err
	}
	err = st.Files().Move(ctx, f, to, key)
	if err != nil {
		dst.Delete(context.WithoutCancel(ctx), key)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil // deleted while it moved
		}
		return false, err
	}
	if err := src.Delete(ctx, f.Key); err != nil {
		slog.Warn("old copy of a moved file not deleted", "id", f.ID, "storage", f.Storage, "err", err)
	}
	return true, nil
}
