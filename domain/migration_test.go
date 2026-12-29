package domain_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func migrationOf(store string, version int) domain.Migration {
	return domain.Migration{Store: store, Version: version, Name: "m", Kind: domain.MigrationExpand,
		SQL: map[string]string{domain.DriverSQLite: "SELECT 1", domain.DriverPostgres: "SELECT 1"}}
}

func TestSchemaRefusalsNameWhatToDo(t *testing.T) {
	behind := domain.SchemaBehind("catalog", 1, 3, false, "")
	assert.Equal(t, domain.CodeSchemaBehind, behind.Code)
	assert.Contains(t, behind.Reason, "arbor admin migrate")
	assert.Contains(t, behind.Reason, "catalog")
	assert.False(t, behind.Retryable)

	unfinished := domain.SchemaBehind("kernel", 2, 3, true, "index_x")
	assert.Contains(t, unfinished.Reason, "index_x")
	assert.Contains(t, unfinished.Reason, "did not finish")

	ahead := domain.SchemaAhead("kernel", 5, 3)
	assert.Equal(t, domain.CodeSchemaAhead, ahead.Code)
	assert.Contains(t, ahead.Reason, "newer Arbor")

	assert.Equal(t, domain.CodeSchemaUnversioned, domain.SchemaUnversioned("arbor.db").Code)
	assert.Contains(t, domain.SchemaUnversioned("arbor.db").Reason, "arbor.db")

	div := domain.SchemaDiverged("kernel", 2, "checksum")
	assert.Equal(t, domain.CodeSchemaDiverged, div.Code)
	assert.Contains(t, div.Reason, "version 2")

	running := domain.MigrateRunning("pid 7")
	assert.Equal(t, domain.CodeMigrateRunning, running.Code)
	assert.Contains(t, running.Reason, "pid 7")
	assert.Equal(t, "conflict", domain.Category(running))
}

func TestValidateMigrations(t *testing.T) {
	require.NoError(t, domain.ValidateMigrations(nil), "a store with no migration is an empty list")
	require.NoError(t, domain.ValidateMigrations([]domain.Migration{migrationOf("a", 1), migrationOf("b", 1), migrationOf("a", 2)}))

	for name, ms := range map[string][]domain.Migration{
		"starts at 2": {migrationOf("a", 2)},
		"gap":         {migrationOf("a", 1), migrationOf("a", 3)},
		"reordered":   {migrationOf("a", 1), migrationOf("a", 3), migrationOf("a", 2)},
		"repeated":    {migrationOf("a", 1), migrationOf("a", 1)},
	} {
		err := domain.ValidateMigrations(ms)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "migration history of a", name)
	}

	noPostgres := migrationOf("a", 1)
	delete(noPostgres.SQL, domain.DriverPostgres)
	assert.ErrorContains(t, domain.ValidateMigrations([]domain.Migration{noPostgres}), "both drivers are required")

	badKind := migrationOf("a", 1)
	badKind.Kind = "sideways"
	assert.ErrorContains(t, domain.ValidateMigrations([]domain.Migration{badKind}), "unknown kind")

	empty := migrationOf("a", 1)
	empty.SQL = map[string]string{domain.DriverSQLite: " ", domain.DriverPostgres: ""}
	assert.ErrorContains(t, domain.ValidateMigrations([]domain.Migration{empty}), "no SQL and no data step")

	nontxData := migrationOf("a", 1)
	nontxData.NonTransactional = true
	nontxData.Data = func(context.Context, domain.MigrationTx) error { return nil }
	assert.ErrorContains(t, domain.ValidateMigrations([]domain.Migration{nontxData}), "non-transactional step has no data step")
}

func TestMigrationChecksumFollowsContent(t *testing.T) {
	a := migrationOf("a", 1)
	assert.Equal(t, a.Checksum(), migrationOf("a", 1).Checksum(), "stable")
	assert.Len(t, a.Checksum(), 64)

	b := migrationOf("a", 1)
	b.SQL[domain.DriverPostgres] = "SELECT 2"
	assert.NotEqual(t, a.Checksum(), b.Checksum(), "either driver's text")

	c := migrationOf("a", 1)
	c.NonTransactional = true
	assert.NotEqual(t, a.Checksum(), c.Checksum(), "transactionality")

	// a text that moves a character across two drivers' boundary is not the same
	d := migrationOf("a", 1)
	d.SQL = map[string]string{domain.DriverSQLite: "SELECT 1S", domain.DriverPostgres: "ELECT 1"}
	assert.NotEqual(t, a.Checksum(), d.Checksum())
}

func TestSplitStatements(t *testing.T) {
	for name, tc := range map[string]struct {
		in   string
		want []string
	}{
		"two":          {"CREATE TABLE a (x int); CREATE INDEX i ON a (x);", []string{"CREATE TABLE a (x int)", "CREATE INDEX i ON a (x)"}},
		"no final ;":   {"SELECT 1;\nSELECT 2", []string{"SELECT 1", "SELECT 2"}},
		"empty":        {" ; ;\n", nil},
		"quoted ;":     {"INSERT INTO t VALUES ('a;b', 'it''s;'); SELECT 1", []string{"INSERT INTO t VALUES ('a;b', 'it''s;')", "SELECT 1"}},
		"identifier":   {`SELECT "a;b" FROM t; SELECT 2`, []string{`SELECT "a;b" FROM t`, "SELECT 2"}},
		"line comment": {"-- one; two\nSELECT 1; -- tail;\nSELECT 2", []string{"-- one; two\nSELECT 1", "-- tail;\nSELECT 2"}},
		"block":        {"/* a; b */ SELECT 1; SELECT 2", []string{"/* a; b */ SELECT 1", "SELECT 2"}},
		"dollar":       {"CREATE FUNCTION f() RETURNS int AS $$ BEGIN RETURN 1; END; $$ LANGUAGE plpgsql; SELECT 1", []string{"CREATE FUNCTION f() RETURNS int AS $$ BEGIN RETURN 1; END; $$ LANGUAGE plpgsql", "SELECT 1"}},
		"dollar tag":   {"DO $body$ BEGIN PERFORM 1; END $body$; SELECT 1", []string{"DO $body$ BEGIN PERFORM 1; END $body$", "SELECT 1"}},
		"a $ param":    {"SELECT $1; SELECT 2", []string{"SELECT $1", "SELECT 2"}},
		"comment only": {"SELECT 1; -- nothing after", []string{"SELECT 1"}},
	} {
		got := domain.SplitStatements(tc.in)
		assert.Equal(t, tc.want, got, name)
	}
}
