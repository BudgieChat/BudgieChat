package file

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
)

// Disk keeps files under Dir (DATA_DIR/files) as ab/cd/<id>; uploads land in tmp/ first.
type Disk struct{ Dir string }

// Key is where a file lives inside Dir. Two levels keep folders small.
func Key(id int64) string {
	return fmt.Sprintf("%02x/%02x/%d", id&0xff, (id>>8)&0xff, id)
}

func (d Disk) path(key string) string { return filepath.Join(d.Dir, filepath.FromSlash(key)) }

func (d Disk) tmp(id int64) string { return filepath.Join(d.Dir, "tmp", strconv.FormatInt(id, 10)) }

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
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// move puts a finished upload in its place.
func (d Disk) move(id int64) error {
	p := d.path(Key(id))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	return os.Rename(d.tmp(id), p)
}

// Remove deletes stored files and the tmp files of these ids. Missing files are fine.
func (d Disk) Remove(ids ...int64) {
	for _, id := range ids {
		for _, p := range []string{d.path(Key(id)), d.tmp(id)} {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("file not removed", "path", p, "err", err)
			}
		}
	}
}

// size is the total of the stored files, tmp left out.
func (d Disk) size() (int64, error) {
	var total int64
	err := filepath.WalkDir(d.Dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && p == filepath.Join(d.Dir, "tmp") {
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
