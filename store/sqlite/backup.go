package sqlite

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strconv"

	"github.com/loaapp/arbor/domain"
)

// Backup writes a consistent copy of the database at src into dst with
// SQLite's own VACUUM INTO: a read transaction over src (its WAL
// included), never a copy of the file under a live WAL. dst must not exist.
// src is opened read-only and its schema is not applied.
func Backup(ctx context.Context, src, dst string) error {
	dsn := "file:" + (&url.URL{Path: src}).EscapedPath() + "?mode=ro&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fail(ctx, "open the source database", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
		return fail(ctx, "copy the database (VACUUM INTO)", err)
	}
	return nil
}

// FreeSpace answers how many bytes a non-privileged writer can still write
// in dir's filesystem. It is a parameter of PreMigrateBackup so a test can
// say the disk is full; DiskFree is the real one.
type FreeSpace func(dir string) (uint64, error)

// PreMigrateBackup is the copy `arbor admin migrate` writes before its first
// step on a SQLite file (docs/2026-12-29-design-migrations.md §8): a
// consistent copy (Backup) beside src named src + ".pre-migrate-" + label,
// in src's own mode, so it is as private as the database. It never replaces
// a backup: a name taken gets ".2", ".3" and so on. The copy is written under
// a ".partial" name and renamed when whole, so a crash leaves no backup that
// looks complete.
//
// First it asks free for the room in src's directory and refuses
// (domain.MigrateNoSpace, writing nothing) when the file and its WAL, which
// is the most the copy can be, do not fit. nil free is the filesystem's
// (DiskFree); where that cannot be known the check is skipped.
func PreMigrateBackup(ctx context.Context, src, label string, free FreeSpace) (string, error) {
	info, err := os.Stat(src)
	if err != nil {
		return "", fail(ctx, "backup: stat the database", err)
	}
	need := uint64(info.Size())
	if w, err := os.Stat(src + "-wal"); err == nil {
		need += uint64(w.Size())
	}
	dir := filepath.Dir(src)
	if free == nil {
		free = DiskFree
	}
	if have, err := free(dir); err == nil && have < need {
		return "", domain.MigrateNoSpace(dir, need, have)
	}
	dst := src + ".pre-migrate-" + label
	for n := 2; ; n++ {
		if _, err := os.Lstat(dst); os.IsNotExist(err) {
			break
		}
		dst = src + ".pre-migrate-" + label + "." + strconv.Itoa(n)
	}
	partial := dst + ".partial"
	_ = os.Remove(partial)
	if err := Backup(ctx, src, partial); err != nil {
		_ = os.Remove(partial)
		return "", err
	}
	if err := os.Chmod(partial, info.Mode().Perm()); err != nil {
		_ = os.Remove(partial)
		return "", fail(ctx, "backup: set the copy's mode", err)
	}
	if f, err := os.Open(partial); err == nil { // on disk before the first step runs
		_ = f.Sync()
		_ = f.Close()
	}
	if err := os.Rename(partial, dst); err != nil {
		_ = os.Remove(partial)
		return "", fail(ctx, "backup: name the copy", err)
	}
	return dst, nil
}

// OpenReadOnly opens the database at path for reading only (mode=ro): it
// applies no schema and writes nothing, so what it reads is the file as the
// operator had it. One connection; the caller closes it.
func OpenReadOnly(path string) (*sql.DB, error) {
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fail(context.Background(), "open the database read-only", err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}
