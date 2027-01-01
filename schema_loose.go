package arbor

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The shape check of a database that is not at this binary's version but is
// one this binary runs on (docs/2026-12-29-design-migrations.md §5, wave M6):
// one a release ahead (an expand of the release after this one ran; a
// database "ahead within the floor"), or one whose only missing steps are
// contract steps (the binary does not use what they remove). The binary
// cannot know what the newer release added, so it is not compared to a fresh
// bootstrap as an equal: the comparison is a subset one.
//
//   - every table and column this binary reads exists, with its type;
//   - no table this binary writes holds a column the binary does not know that
//     is NOT NULL with no default (its inserts would fail: the failure an
//     expand migration must never cause the previous release);
//   - on Postgres, for the kernel, every routine this binary calls exists
//     under the same name and arguments with the same kind, result type and
//     input parameter names (a routine the newer release added under another
//     name or signature is no concern of this binary's, and a body that
//     differs is the newer release's improvement), and every view it reads
//     exists.
//
// Indexes, table definitions, defaults, constraints, triggers and the
// routines' bodies are not compared: they are what a release changes under a
// binary that keeps its signatures (the routine rules of design §6). A
// database at the binary's version is still compared whole, as before.

// looseStore reports whether the named store of the database coord holds is
// in a state the subset comparison is for: the version check says it is
// ahead of ms within the floor, or has only contract steps left.
func looseStore(ctx context.Context, coord domain.CoordinationStore, name string, ms []domain.Migration) bool {
	backend, database := versionBackend(coord)
	if backend == nil {
		return false
	}
	v, err := domain.NewMigrator(backend, SystemClock{}, "", domain.MigrateOptions{}).Open(ctx, ms, database)
	if err != nil {
		return false
	}
	for _, s := range v.Stores {
		if s.Store == name {
			return s.Ahead || s.ContractPending
		}
	}
	return false
}

// versionBackend is the version table's backend over the database coord
// holds, and the database's name; nil for a store in process.
func versionBackend(coord domain.CoordinationStore) (domain.MigrationBackend, string) {
	switch c := storeBase(coord).(type) {
	case *sqlite.Store:
		return sqlite.NewMigrationBackend(c.DB(), c.Path()), c.Path()
	case *postgres.CoordinationStore:
		return postgres.NewMigrationBackend(c.Pool()), c.Pool().Config().ConnConfig.Database
	}
	return nil, ""
}

// looseDiffShapes lists what live lacks of expected's tables and columns,
// and the columns it holds with another type; the extras are not named (see
// extraRequired).
func looseDiffShapes(expected, live schemaShape) []domain.Detail {
	var tables []string
	for t := range expected {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	var out []domain.Detail
	for _, t := range tables {
		have, ok := live[t]
		if !ok {
			out = append(out, domain.SchemaDiff(t, "missing", "table "+t+" is missing"))
			continue
		}
		var cols []string
		for c := range expected[t] {
			cols = append(cols, c)
		}
		sort.Strings(cols)
		for _, c := range cols {
			found, ok := have[c]
			switch {
			case !ok:
				out = append(out, domain.SchemaDiff(t+"."+c, "missing", "column "+c+" ("+expected[t][c]+") is missing"))
			case found != expected[t][c]:
				out = append(out, domain.SchemaDiff(t+"."+c, "type", "expected "+expected[t][c]+", found "+found))
			}
		}
	}
	return out
}

// extraRequired names the columns of expected's tables that live holds,
// that expected does not, and that are NOT NULL with no default: what an
// insert of this binary's would fail on. required is every such column of the
// live database by table.
func extraRequired(expected schemaShape, required map[string][]string) []domain.Detail {
	var tables []string
	for t := range required {
		if _, mine := expected[t]; mine {
			tables = append(tables, t)
		}
	}
	sort.Strings(tables)
	var out []domain.Detail
	for _, t := range tables {
		cols := append([]string(nil), required[t]...)
		sort.Strings(cols)
		for _, c := range cols {
			if _, known := expected[t][c]; !known {
				out = append(out, domain.SchemaDiff(t+"."+c, "extra", fmt.Sprintf("column %s is NOT NULL with no default, and this Arbor's inserts into %s do not set it: a migration that adds a column to a table the previous release writes adds it nullable or with a default", c, t)))
			}
		}
	}
	return out
}

// sqliteRequired is the NOT NULL columns with no default of every table of db
// (a primary key the table makes itself, and a generated column, need none).
func sqliteRequired(ctx context.Context, db *sql.DB) (map[string][]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT m.name, x.name
  FROM sqlite_master m JOIN pragma_table_xinfo(m.name) x
 WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND x."notnull" = 1 AND x.dflt_value IS NULL AND x.pk = 0 AND x.hidden = 0`)
	if err != nil {
		return nil, schemaFail(ctx, "read sqlite columns", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var t, c string
		if err := rows.Scan(&t, &c); err != nil {
			return nil, schemaFail(ctx, "read sqlite columns", err)
		}
		out[t] = append(out[t], c)
	}
	return out, rows.Err()
}

// postgresRequired is sqliteRequired for one schema of Postgres.
func postgresRequired(ctx context.Context, tx pgx.Tx, schema string) (map[string][]string, error) {
	rows, err := tx.Query(ctx, `SELECT c.table_name, c.column_name
  FROM information_schema.columns c
  JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
 WHERE c.table_schema = $1 AND t.table_type = 'BASE TABLE' AND c.is_nullable = 'NO' AND c.column_default IS NULL
   AND c.is_identity = 'NO' AND c.is_generated = 'NEVER'`, schema)
	if err != nil {
		return nil, schemaFail(ctx, "read postgres columns", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var t, c string
		if err := rows.Scan(&t, &c); err != nil {
			return nil, schemaFail(ctx, "read postgres columns", err)
		}
		out[t] = append(out[t], c)
	}
	return out, rows.Err()
}

// compareSQLiteLoose is compareSQLite for a database ahead of the binary.
func compareSQLiteLoose(ctx context.Context, live *sql.DB, ddl string) ([]domain.Detail, error) {
	fresh, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, schemaFail(ctx, "open the throwaway sqlite database", err)
	}
	defer fresh.Close()
	fresh.SetMaxOpenConns(1)
	if _, err := fresh.ExecContext(ctx, ddl); err != nil {
		return nil, schemaFail(ctx, "run the DDL in the throwaway sqlite database", err)
	}
	expected, err := sqliteShape(ctx, fresh)
	if err != nil {
		return nil, err
	}
	have, err := sqliteShape(ctx, live)
	if err != nil {
		return nil, err
	}
	diffs := looseDiffShapes(expected, have)
	required, err := sqliteRequired(ctx, live)
	if err != nil {
		return nil, err
	}
	diffs = append(diffs, extraRequired(expected, required)...)
	wantObjects, err := sqliteObjects(ctx, fresh)
	if err != nil {
		return nil, err
	}
	haveObjects, err := sqliteObjects(ctx, live)
	if err != nil {
		return nil, err
	}
	return append(diffs, viewsExist(wantObjects, haveObjects)...), nil
}

// viewsExist names the views of expected that live lacks: a view's definition
// is the newer release's to improve.
func viewsExist(expected, live objectShape) []domain.Detail {
	var names []string
	for n := range expected.views {
		if _, ok := live.views[n]; !ok {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var out []domain.Detail
	for _, n := range names {
		out = append(out, domain.SchemaDiff("view "+n, "missing", "view "+n+" is missing"))
	}
	return out
}

// routinesExist names the routines of want that live lacks, or holds with a
// kind, result or input parameter names this binary cannot call it by (the
// signature half of diffRoutines: a body is the newer release's).
func routinesExist(live, want map[[2]string]routineSignature) []domain.Detail {
	var keys [][2]string
	for k := range want {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	var out []domain.Detail
	for _, k := range keys {
		if _, ok := live[k]; !ok {
			out = append(out, domain.SchemaDiff("routine "+k[0], "missing", fmt.Sprintf("%s(%s) is missing: a routine a release still calls is kept, under its name and arguments, until a contract migration of a later release drops it", k[0], want[k].args)))
		}
	}
	sig, _ := diffRoutines(live, want)
	return append(out, sig...)
}

// comparePostgresLoose is comparePostgres for a database ahead of the
// binary (procs, when not empty, is the kernel's procedures file).
func comparePostgresLoose(ctx context.Context, pool *pgxpool.Pool, ddl, procs string) (postgresResult, error) {
	var res postgresResult
	tx, err := pool.Begin(ctx)
	if err != nil {
		return res, schemaFail(ctx, "begin", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var liveSchema string
	var pid int
	if err := tx.QueryRow(ctx, `SELECT current_schema(), current_database(), pg_backend_pid()`).Scan(&liveSchema, &res.database, &pid); err != nil {
		return res, schemaFail(ctx, "read the live schema's name", err)
	}
	have, err := postgresShape(ctx, tx, liveSchema)
	if err != nil {
		return res, err
	}
	required, err := postgresRequired(ctx, tx, liveSchema)
	if err != nil {
		return res, err
	}
	var names []string
	var liveRoutines map[[2]string]routineSignature
	var haveObjects objectShape
	if procs != "" {
		for n := range postgres.ExpectedRoutines() {
			names = append(names, n)
		}
		sort.Strings(names)
		if liveRoutines, err = routineSignatures(ctx, tx, liveSchema, names); err != nil {
			return res, err
		}
		if haveObjects, err = postgresObjects(ctx, tx, liveSchema, res.database, true); err != nil {
			return res, err
		}
	}
	throwaway := pgx.Identifier{fmt.Sprintf("arbor_schemacheck_%d", pid)}.Sanitize()
	if _, err := tx.Exec(ctx, "CREATE SCHEMA "+throwaway); err != nil {
		return res, schemaFail(ctx, "create the throwaway schema", err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL search_path TO "+throwaway); err != nil {
		return res, schemaFail(ctx, "set the search path", err)
	}
	for _, stmt := range splitSQL(ddl) {
		if !runsInThrowaway(stmt) {
			continue
		}
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return res, schemaFail(ctx, "run the DDL in the throwaway schema ("+firstWords(stmt)+")", err)
		}
	}
	bare := strings.Trim(throwaway, `"`)
	expected, err := postgresShape(ctx, tx, bare)
	if err != nil {
		return res, err
	}
	res.diffs = append(looseDiffShapes(expected, have), extraRequired(expected, required)...)
	if procs != "" {
		if _, err := tx.Exec(ctx, procs); err != nil {
			return res, schemaFail(ctx, "run the procedures in the throwaway schema", err)
		}
		wantRoutines, err := routineSignatures(ctx, tx, bare, names)
		if err != nil {
			return res, err
		}
		res.diffs = append(res.diffs, routinesExist(liveRoutines, wantRoutines)...)
		procViews, err := postgresObjects(ctx, tx, bare, res.database, true)
		if err != nil {
			return res, err
		}
		res.diffs = append(res.diffs, viewsExist(procViews, haveObjects)...)
	}
	return res, nil
}
