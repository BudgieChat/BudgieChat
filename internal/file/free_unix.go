//go:build linux || darwin

package file

import (
	"path/filepath"
	"syscall"
)

// space is the free and the total bytes of the disk that holds Dir; ok is false
// when it cannot tell.
func (d Disk) space() (free, total int64, ok bool) {
	var st syscall.Statfs_t
	// Dir is made by the first upload; before that its parent is the same disk
	if syscall.Statfs(d.Dir, &st) != nil && syscall.Statfs(filepath.Dir(d.Dir), &st) != nil {
		return 0, 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), true
}
