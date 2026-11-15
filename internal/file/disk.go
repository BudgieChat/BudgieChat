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
	"time"
)

// Disk keeps files under Dir (DATA_DIR/files) as ab/cd/<id>; uploads land in tmp/ first.
type Disk struct{ Dir string }

// Key is where a file lives inside Dir. Two levels keep folders small.
func Key(id int64) string {
	return fmt.Sprintf("%02x/%02x/%d", id&0xff, (id>>8)&0xff, id)
}

func (d Disk) path(key string) string { return filepath.Join(d.Dir, filepath.FromSlash(key)) }

func (d Disk) tmp(id int64) string { return filepath.Join(d.Dir, "tmp", strconv.FormatInt(id, 10)) }

// lost is where a stored file goes when no row knows it; see sweep.
func (d Disk) lost(id int64) string { return filepath.Join(d.Dir, "lost", strconv.FormatInt(id, 10)) }

// room says if n more bytes leave enough free space for the database and the
// admin's cleanup: 1 GB, or 5% on a disk smaller than 20 GB.
func (d Disk) room(n int64) bool {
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

func (d Disk) NewKey(id int64) string { return Key(id) }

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

// list returns the stored, tmp and lost files by id, with their mtimes.
// Names that are not ids are left alone.
func (d Disk) list() (stored, tmp, lost map[int64]time.Time, err error) {
	stored, tmp, lost = map[int64]time.Time{}, map[int64]time.Time{}, map[int64]time.Time{}
	tmpDir, lostDir := filepath.Join(d.Dir, "tmp"), filepath.Join(d.Dir, "lost")
	err = filepath.WalkDir(d.Dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		id, perr := strconv.ParseInt(e.Name(), 10, 64)
		info, ierr := e.Info()
		if perr != nil || ierr != nil {
			return nil
		}
		switch {
		case filepath.Dir(p) == tmpDir:
			tmp[id] = info.ModTime()
		case filepath.Dir(p) == lostDir:
			lost[id] = info.ModTime()
		case p == d.path(Key(id)):
			stored[id] = info.ModTime()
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

// size is the total of the stored files, tmp and lost left out.
func (d Disk) size() (int64, error) {
	var total int64
	err := filepath.WalkDir(d.Dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && (p == filepath.Join(d.Dir, "tmp") || p == filepath.Join(d.Dir, "lost")) {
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
