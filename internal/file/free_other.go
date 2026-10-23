//go:build !linux && !darwin

package file

func (d Disk) space() (free, total int64, ok bool) { return 0, 0, false }
