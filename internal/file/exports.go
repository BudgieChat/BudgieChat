package file

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const partial = ".part" // an export being written

// NewExportName is a random name: nothing about the user is in the folder.
func NewExportName() string { return rand.Text() + ".zip" }

// ExportPath is where a finished export is.
func (d Disk) ExportPath(name string) string {
	return filepath.Join(d.Dir, "exports", filepath.Base(name))
}

// CreateExport opens the export for writing; FinishExport gives it its name.
func (d Disk) CreateExport(name string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Join(d.Dir, "exports"), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(d.ExportPath(name)+partial, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
}

func (d Disk) FinishExport(name string) error {
	return os.Rename(d.ExportPath(name)+partial, d.ExportPath(name))
}

// RemoveExport deletes the export, finished or not.
func (d Disk) RemoveExport(name string) error {
	var errs error
	for _, p := range []string{d.ExportPath(name), d.ExportPath(name) + partial} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = errors.Join(errs, err)
		}
	}
	return errs
}

// DropExports deletes the exports keep does not name. It lists the folder
// before it asks, so one that starts meanwhile is safe.
func (d Disk) DropExports(keep func() ([]string, error)) error {
	list, err := os.ReadDir(filepath.Join(d.Dir, "exports"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	names, err := keep()
	for _, e := range list {
		if name := strings.TrimSuffix(e.Name(), partial); err == nil && !slices.Contains(names, name) {
			err = d.RemoveExport(name)
		}
	}
	return err
}
