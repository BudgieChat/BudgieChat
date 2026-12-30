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
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Disk keeps files under Dir (DATA_DIR/files) as ws/<workspace>/ab/cd/<id>; uploads land in tmp/ first.
type Disk struct{ Dir string }

// Key is where a file lives, in Dir or a bucket. A workspace's files share one
// prefix, so they go or get copied together; two levels keep folders small.
func Key(ws, id int64) string {
	return fmt.Sprintf("ws/%d/%02x/%02x/%d", ws, id&0xff, (id>>8)&0xff, id)
}

func (d Disk) path(key string) string { return filepath.Join(d.Dir, filepath.FromSlash(key)) }

func (d Disk) tmp(id int64) string { return filepath.Join(d.Dir, "tmp", strconv.FormatInt(id, 10)) }

// lost is where a stored file goes when no row knows it; see sweep.
func (d Disk) lost(ws, id int64) string {
	return filepath.Join(d.Dir, "lost", strconv.FormatInt(ws, 10), strconv.FormatInt(id, 10))
}

// Room says if n more bytes leave enough free space for the database and the
// admin's cleanup: 1 GB, or 5% on a disk smaller than 20 GB.
func (d Disk) Room(n int64) bool {
	free, total, ok := d.space()
	return !ok || free-n >= keepFree(total)
}

func keepFree(total int64) int64 { return min(1<<30, total/20) }

// writeTmp copies r into the tmp file of id and returns the byte count.
func (d Disk) writeTmp(id int64, r io.Reader) (int64, error) {
	if err := os.MkdirAll(filepath.Join(d.Dir, "tmp"), 0o750); err != nil {
		return 0, err
	}
	f, err := os.Create(d.tmp(id))
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, r)
	if err == nil {
		// before the row says ready: after a power cut ext4 can leave a 0 byte file
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return n, err
}

func (d Disk) NewKey(ws, id int64) string { return Key(ws, id) }

// Put moves a finished upload in its place. It never replaces a file there: that
// id may belong to another copy of the database. The folder is synced so the
// rename sticks; this runs before the commit, off the writer.
func (d Disk) Put(_ context.Context, key, tmp string, _ int64) error {
	if err := rename(tmp, d.path(key)); err != nil {
		return err
	}
	f, err := os.Open(filepath.Dir(d.path(key)))
	if err == nil {
		err = f.Sync()
		f.Close()
	}
	if err != nil {
		slog.Warn("folder not synced", "key", key, "err", err)
	}
	return nil
}

func (d Disk) Open(_ context.Context, key string) (io.ReadCloser, error) {
	return os.Open(d.path(key))
}

func (d Disk) Serve(w http.ResponseWriter, r *http.Request, key string, size int64, modtime time.Time) error {
	f, err := os.Open(d.path(key))
	if err != nil {
		return err
	}
	defer f.Close()
	// a file of another db copy (restore) has the same id; do not hand it out
	if info, err := f.Stat(); err != nil {
		return err
	} else if info.Size() != size {
		return fmt.Errorf("%d bytes on disk, the db says %d: %w", info.Size(), size, fs.ErrNotExist)
	}
	http.ServeContent(w, r, "", modtime, f)
	return nil
}

func (d Disk) Delete(_ context.Context, key string) error {
	if key == "" {
		return nil // never the folder itself
	}
	if err := os.Remove(d.path(key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (d Disk) removeTmp(id int64) {
	if err := os.Remove(d.tmp(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("tmp file not removed", "id", id, "err", err)
	}
}

// found is a stored or lost file: its workspace and mtime.
type found struct {
	ws  int64
	mod time.Time
}

// list returns the stored, tmp and lost files by id, with their mtimes.
// Names that are not ids, and paths of no known shape, are left alone.
func (d Disk) list() (stored map[int64]found, tmp map[int64]time.Time, lost map[int64]found, err error) {
	stored, tmp, lost = map[int64]found{}, map[int64]time.Time{}, map[int64]found{}
	err = filepath.WalkDir(d.Dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		id, perr := strconv.ParseInt(e.Name(), 10, 64)
		info, ierr := e.Info()
		rel, rerr := filepath.Rel(d.Dir, p)
		if perr != nil || ierr != nil || rerr != nil {
			return nil
		}
		// tmp/<id>, lost/<ws>/<id> or ws/<ws>/ab/cd/<id>
		parts := strings.Split(filepath.ToSlash(rel), "/")
		switch {
		case len(parts) == 2 && parts[0] == "tmp":
			tmp[id] = info.ModTime()
		case len(parts) == 3 && parts[0] == "lost":
			if ws, err := strconv.ParseInt(parts[1], 10, 64); err == nil && d.lost(ws, id) == p {
				lost[id] = found{ws, info.ModTime()}
			}
		case len(parts) == 5 && parts[0] == "ws":
			if ws, err := strconv.ParseInt(parts[1], 10, 64); err == nil && d.path(Key(ws, id)) == p {
				stored[id] = found{ws, info.ModTime()}
			}
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return stored, tmp, lost, err
}

// rename moves a file, making the folder it goes to. A file already there wins.
func rename(from, to string) error {
	if _, err := os.Stat(to); err == nil {
		return fs.ErrExist
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// size is the total of the stored files; tmp, lost and exports are left out.
func (d Disk) size() (int64, error) {
	var total int64
	err := filepath.WalkDir(d.Dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && (p == filepath.Join(d.Dir, "tmp") || p == filepath.Join(d.Dir, "lost") || p == filepath.Join(d.Dir, "exports")) {
			return filepath.SkipDir
		}
		if e.Type().IsRegular() {
			info, err := e.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	return total, err
}
