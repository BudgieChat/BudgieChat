package file

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
)

// Storage keeps the bytes of ready files. The rest of the server sees only
// this: whether a file is on this server's disk or in an s3 bucket is a detail
// of the storage its row names.
type Storage interface {
	// NewKey is where the file with this id of workspace ws will be.
	NewKey(ws, id int64) string
	// Put stores the finished upload at the local path tmp as key. It never
	// replaces bytes already at key.
	Put(ctx context.Context, key, tmp string, size int64) error
	// Open reads a stored file; fs.ErrNotExist when it is not there.
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	// Serve writes a stored file to w, with Range. The caller sets the content
	// headers. fs.ErrNotExist, before anything is written, when it is not there
	// or (on disk) its size is not size.
	Serve(w http.ResponseWriter, r *http.Request, key string, size int64, modtime time.Time) error
	// Delete removes a stored file; a missing one is fine.
	Delete(ctx context.Context, key string) error
}

// ErrStorageNotSet: files.storage is s3, but the s3 settings are not complete.
var ErrStorageNotSet = errors.New("the s3 settings are not complete")

// Stores gives each workspace its storages. Disk is always there: uploads land
// in its tmp folder first, and files stay where their row says until moved.
type Stores struct {
	Disk     Disk
	Settings *settings.Store // nil: everything on disk
}

// For is the storage a file's row names.
func (s Stores) For(ws int64, name string) (Storage, error) {
	switch name {
	case "disk":
		return s.Disk, nil
	case "s3":
		c := S3FromSettings(s.Settings, ws)
		if !c.set() {
			return nil, ErrStorageNotSet
		}
		return c, nil
	}
	return nil, fmt.Errorf("unknown storage %q", name)
}

// New is where new uploads of the workspace go: the files.storage setting.
func (s Stores) New(ws int64) (string, Storage, error) {
	name := "disk"
	if s.Settings != nil {
		name = settings.Get[string](s.Settings, ws, "files.storage")
	}
	st, err := s.For(ws, name)
	return name, st, err
}

var removeTimeout = 30 * time.Second // tests shorten it

// Remove deletes the bytes of freed files, after the commit that freed them,
// and any tmp file of their ids. Failures are logged: the row is gone already.
// Each delete gets removeTimeout, so a dead s3 cannot hang a request or the cleanup.
func (s Stores) Remove(ctx context.Context, files ...model.StoredFile) {
	ctx = context.WithoutCancel(ctx)
	for _, f := range files {
		if err := s.Delete(ctx, f); err != nil {
			slog.Warn("file not removed", "id", f.ID, "storage", f.Storage, "err", err)
		}
	}
}

// Delete removes the bytes of one freed file, wherever they are: its storage,
// tmp, or lost/ when a sweep was there first.
func (s Stores) Delete(ctx context.Context, f model.StoredFile) error {
	s.Disk.removeTmp(f.ID)
	if err := os.Remove(s.Disk.lost(f.WS, f.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	st, err := s.For(f.WS, f.Storage)
	if err != nil || f.Key == "" {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, removeTimeout)
	defer cancel()
	return st.Delete(ctx, f.Key)
}
