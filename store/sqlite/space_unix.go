//go:build unix

package sqlite

import (
	"syscall"
)

// DiskFree is the bytes a non-privileged writer can still write in dir's
// filesystem (statfs's available blocks).
func DiskFree(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
