package postgres

import (
	"embed"
	"io/fs"

	"github.com/loaapp/arbor/domain"
)

//go:embed migrations/*.postgres.sql
var migrationFiles embed.FS

// Migrations is the connections store's migrations for Postgres, beside Schema()
// (docs/2026-12-29-design-migrations.md §3): migrations/NNNN_name.postgres.sql,
// version 1 first. The root merges the two drivers' lists (domain.MergeMigrations)
// and orders the stores' lists (migrate.go).
func Migrations() []domain.Migration {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err) // the embed layout is fixed at build time
	}
	ms, err := domain.MigrationFiles("connections", domain.DriverPostgres, sub)
	if err != nil {
		panic(err) // a defect of the build, which the store's tests catch
	}
	return ms
}
