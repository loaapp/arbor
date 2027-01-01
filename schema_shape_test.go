package arbor

import (
	"context"
	"database/sql"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/postgres"
)

// The shape documents of the migration proofs (docs/2026-12-29-design-
// migrations.md §4, wave M4), built from the functions the schema check
// itself uses, so a difference the check can see is a difference a document
// shows. A test file: the binary never builds a document.
//
// In a Postgres document, with their signatures only (wave M6): the kernel's
// routines and views (002_procs.sql); a routine's body is the release's to
// improve and is the strict check's, not the document's. Not in a document:
// the version tables themselves (arbor_migration, arbor_migration_state),
// which no store owns.

// isMigrationTable is a table of the version history, not of a store.
func isMigrationTable(name string) bool { return strings.HasPrefix(name, "arbor_migration") }

// shapeOfSQLite is the shape of the tables, indexes, views and table
// statements of db.
func shapeOfSQLite(ctx context.Context, db *sql.DB) (migratetest.Shape, error) {
	out := migratetest.NewShape("sqlite")
	tables, err := sqliteShape(ctx, db)
	if err != nil {
		return out, err
	}
	for t, cols := range tables {
		if !isMigrationTable(t) {
			out.Tables[t] = cols
		}
	}
	objs, err := sqliteObjects(ctx, db)
	if err != nil {
		return out, err
	}
	for name, def := range objs.indexes {
		if !isMigrationTable(def[0]) {
			out.Indexes[name] = def[0] + " | " + def[1]
		}
	}
	for name, def := range objs.views {
		out.Views[name] = def
	}
	stmts, err := sqliteTableSQL(ctx, db)
	if err != nil {
		return out, err
	}
	for t, s := range stmts {
		if !isMigrationTable(t) {
			out.Defs["table|"+t] = s
		}
	}
	return out, nil
}

// ShapeOfPostgres is the shape of the current schema of the pool's
// database: its base tables, indexes, and what the tables are made of
// (defaults, constraints, sequences, triggers).
func ShapeOfPostgres(ctx context.Context, pool *pgxpool.Pool) (migratetest.Shape, error) {
	out := migratetest.NewShape("postgres")
	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, schemaFail(ctx, "begin", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var schema, database string
	if err := tx.QueryRow(ctx, `SELECT current_schema(), current_database()`).Scan(&schema, &database); err != nil {
		return out, schemaFail(ctx, "read the schema's name", err)
	}
	tables, err := postgresShape(ctx, tx, schema)
	if err != nil {
		return out, err
	}
	for t, cols := range tables {
		if !isMigrationTable(t) {
			out.Tables[t] = cols
		}
	}
	objs, err := postgresObjects(ctx, tx, schema, database, true)
	if err != nil {
		return out, err
	}
	for name, def := range objs.indexes {
		if !isMigrationTable(def[0]) {
			out.Indexes[name] = def[0] + " | " + def[1]
		}
	}
	for name, def := range objs.views {
		out.Views[name] = def
	}
	names := make([]string, 0)
	for n := range postgres.ExpectedRoutines() {
		names = append(names, n)
	}
	sort.Strings(names)
	routines, err := routineSignatures(ctx, tx, schema, names)
	if err != nil {
		return out, err
	}
	for k, r := range routines {
		out.Routines[k[0]+"("+k[1]+")"] = r.kind + " " + r.inNames + " -> " + r.result
	}
	defs, err := readPostgresDefs(ctx, tx, schema)
	if err != nil {
		return out, err
	}
	for k, v := range defs {
		if !isMigrationTable(k.table) {
			out.Defs[k.kind+"|"+k.table+"|"+k.name] = v
		}
	}
	triggers, err := readTriggers(ctx, tx, schema)
	if err != nil {
		return out, err
	}
	for name, tg := range triggers {
		if !isMigrationTable(tg[0]) {
			out.Defs["trigger|"+tg[0]+"|"+name] = tg[1]
		}
	}
	return out, nil
}

// sortedNames is the keys of a map in order.
func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
