package domain_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

const baselineHeader = "-- kind: baseline\n-- release: v0.1.0\n-- floor: v0.1.0\n"

func TestMigrationFilesReadOneDriversList(t *testing.T) {
	fsys := fstest.MapFS{
		"0002_add_note.sqlite.sql":       {Data: []byte("-- kind: expand\n-- transactional: false\nALTER TABLE t ADD COLUMN note TEXT;\n")},
		"0001_baseline.sqlite.sql":       {Data: []byte(baselineHeader + "-- the baseline\n")},
		"0001_baseline.postgres.sql":     {Data: []byte("not this driver's")},
		"README.md":                      {Data: []byte("not a migration")},
		"nested/0003_ignored.sqlite.sql": {Data: []byte("-- kind: expand\nSELECT 1;")},
	}
	ms, err := domain.MigrationFiles("catalog", domain.DriverSQLite, fsys)
	require.NoError(t, err)
	require.Len(t, ms, 2)
	assert.Equal(t, "catalog", ms[0].Store)
	assert.Equal(t, 1, ms[0].Version)
	assert.Equal(t, "baseline", ms[0].Name)
	assert.Equal(t, domain.MigrationBaseline, ms[0].Kind)
	assert.Equal(t, "v0.1.0", ms[0].Release)
	assert.Equal(t, "v0.1.0", ms[0].Floor)
	assert.Equal(t, baselineHeader+"-- the baseline\n", ms[0].SQL[domain.DriverSQLite], "the file's whole text is the SQL, so an edit to a comment changes the checksum")
	assert.Equal(t, 2, ms[1].Version)
	assert.Equal(t, "add_note", ms[1].Name)
	assert.Equal(t, domain.MigrationExpand, ms[1].Kind)
	assert.True(t, ms[1].NonTransactional)
}

func TestMigrationFilesRefuseWhatIsNotAMigration(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"a gap":               {"0001_a.sqlite.sql": {Data: []byte("-- kind: baseline\nSELECT 1;")}, "0003_b.sqlite.sql": {Data: []byte("-- kind: expand\nSELECT 1;")}},
		"no kind":             {"0001_a.sqlite.sql": {Data: []byte("SELECT 1;")}},
		"an unknown kind":     {"0001_a.sqlite.sql": {Data: []byte("-- kind: rename\nSELECT 1;")}},
		"an unknown header":   {"0001_a.sqlite.sql": {Data: []byte("-- kind: baseline\n-- flavour: odd\nSELECT 1;")}},
		"a bad file name":     {"1_a.sqlite.sql": {Data: []byte("-- kind: baseline\nSELECT 1;")}},
		"a repeated version":  {"0001_a.sqlite.sql": {Data: []byte("-- kind: baseline\nSELECT 1;")}, "0001_b.sqlite.sql": {Data: []byte("-- kind: expand\nSELECT 1;")}},
		"a bad transactional": {"0001_a.sqlite.sql": {Data: []byte("-- kind: baseline\n-- transactional: maybe\nSELECT 1;")}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.MigrationFiles("s", domain.DriverSQLite, fsys)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "internal"), "a defect of the build: %v", err)
		})
	}
	_, err := domain.MigrationFiles("s", "oracle", fstest.MapFS{})
	require.Error(t, err, "a driver nobody has")
}

func TestMergeMigrationsJoinsTheDriversLists(t *testing.T) {
	lite := []domain.Migration{{Store: "s", Version: 1, Name: "baseline", Kind: domain.MigrationBaseline, SQL: map[string]string{domain.DriverSQLite: "a"}}}
	pg := []domain.Migration{{Store: "s", Version: 1, Name: "baseline", Kind: domain.MigrationBaseline, SQL: map[string]string{domain.DriverPostgres: "b"}}}
	ms, err := domain.MergeMigrations(lite, pg)
	require.NoError(t, err)
	require.Len(t, ms, 1)
	assert.Equal(t, map[string]string{domain.DriverSQLite: "a", domain.DriverPostgres: "b"}, ms[0].SQL)
	require.NoError(t, domain.ValidateMigrations(ms))

	for name, other := range map[string][]domain.Migration{
		"a driver with one fewer": nil,
		"another name":            {{Store: "s", Version: 1, Name: "start", Kind: domain.MigrationBaseline, SQL: map[string]string{domain.DriverPostgres: "b"}}},
		"another kind":            {{Store: "s", Version: 1, Name: "baseline", Kind: domain.MigrationExpand, SQL: map[string]string{domain.DriverPostgres: "b"}}},
		"another release":         {{Store: "s", Version: 1, Name: "baseline", Kind: domain.MigrationBaseline, Release: "v1", SQL: map[string]string{domain.DriverPostgres: "b"}}},
		"another transaction":     {{Store: "s", Version: 1, Name: "baseline", Kind: domain.MigrationBaseline, NonTransactional: true, SQL: map[string]string{domain.DriverPostgres: "b"}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.MergeMigrations(lite, other)
			require.Error(t, err, "a migration one driver has and the other does not agree on is a defect of the build")
		})
	}
}

func TestMigrationFilesReadTheArchiveWriteVersion(t *testing.T) {
	fsys := fstest.MapFS{
		"0001_baseline.sqlite.sql": {Data: []byte("-- kind: baseline\nSELECT 1;")},
		"0002_a.sqlite.sql":        {Data: []byte("-- kind: expand\n-- archive-write: 24\nSELECT 1;")},
	}
	ms, err := domain.MigrationFiles("s", domain.DriverSQLite, fsys)
	require.NoError(t, err)
	assert.Equal(t, 0, ms[0].ArchiveWrite)
	assert.Equal(t, 24, ms[1].ArchiveWrite)

	_, err = domain.MigrationFiles("s", domain.DriverSQLite, fstest.MapFS{"0001_a.sqlite.sql": {Data: []byte("-- kind: baseline\n-- archive-write: many\nSELECT 1;")}})
	require.Error(t, err)
}
