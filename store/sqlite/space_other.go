//go:build !unix

package sqlite

import "errors"

// DiskFree cannot be known here: PreMigrateBackup skips the check.
func DiskFree(string) (uint64, error) {
	return 0, errors.New("free space is not known on this platform")
}
