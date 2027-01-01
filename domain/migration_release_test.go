package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompareRelease(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
		ok   bool
	}{
		{"v0.0.1", "v0.0.1", 0, true},
		{"v0.0.1", "v0.0.2", -1, true},
		{"v1.10.0", "v1.9.9", 1, true},
		{"v1.2.3-rc1", "v1.2.3", -1, true},
		{"v1.2.3", "v1.2.3-rc1", 1, true},
		{"v1.2.3-rc1", "v1.2.3-rc2", -1, true},
		{"1.2.3", "v1.2.3", 0, true},
		{"v1.2.3+build5", "v1.2.3", 0, true},
		{"main", "v1.2.3", -1, false},
		{"v1.2", "v1.2.3", -1, false},
	} {
		got, ok := tryCompareRelease(c.a, c.b)
		assert.Equal(t, c.want, got, "%s vs %s", c.a, c.b)
		assert.Equal(t, c.ok, ok, "%s vs %s", c.a, c.b)
	}
}

func TestSchemaReleaseAndFloor(t *testing.T) {
	ms := []Migration{{Release: "v1.0.0"}, {Release: "v1.2.0"}, {Release: ""}, {Release: "v1.1.0"}}
	assert.Equal(t, "v1.2.0", schemaRelease(ms))
	assert.Equal(t, "", schemaRelease([]Migration{{}}), "no release named")

	rows := []MigrationRow{{Floor: "v1.0.0"}, {Floor: "v1.2.0"}}
	top, ok := floorMet(rows, "v1.2.0")
	assert.True(t, ok)
	assert.Equal(t, "v1.2.0", top, "the highest floor")
	_, ok = floorMet(rows, "v1.1.9")
	assert.False(t, ok, "a floor above the binary's release")
	_, ok = floorMet([]MigrationRow{{Floor: ""}}, "v1.2.0")
	assert.False(t, ok, "no floor recorded")
	_, ok = floorMet(rows, "")
	assert.False(t, ok, "a binary with no release meets no floor")
	_, ok = floorMet([]MigrationRow{{Floor: "weird"}}, "v1.2.0")
	assert.False(t, ok, "an unreadable floor")

	assert.Equal(t, "v1.2.0", releaseNeeded(rows))
	assert.Equal(t, "v0.9.0", releaseNeeded([]MigrationRow{{Release: "v0.9.0"}, {Release: "v0.8.0"}}), "no floor: the release that introduced them")
	assert.Equal(t, "", releaseNeeded([]MigrationRow{{}}))
}

func TestSchemaRefusalsNameTheCommandOrRelease(t *testing.T) {
	assert.Contains(t, SchemaAheadNeeds("kernel", 5, 3, "v1.4.0").Reason, "v1.4.0")
	assert.Contains(t, SchemaAheadNeeds("kernel", 5, 3, "").Reason, "newer Arbor", "no release known")
	assert.Contains(t, SchemaUnversioned("arbor.db").Reason, "arbor admin migrate")
	assert.Contains(t, SchemaDiverged("kernel", 2, "x").Reason, "arbor admin migrate --plan")
}

func TestTheReleaseListIsTheMigrationsNamedReleasesByVersion(t *testing.T) {
	ms := []Migration{{Release: "v1.10.0"}, {Release: "v1.2.0"}, {Release: "unreleased"}, {Release: "v1.2.0"}, {Release: ""}, {Release: "v1.1.0"}}
	rel := ReleasesOf(ms)
	assert.Equal(t, Releases{"v1.1.0", "v1.2.0", "v1.10.0", "unreleased"}, rel, "semver, not text; what no tag carries last")
	assert.Equal(t, 2, rel.Rank("v1.10.0"))
	assert.Equal(t, 3, rel.Rank(""), "a migration with no release is the unreleased one")
	assert.Equal(t, -1, rel.Rank("v9.0.0"))
	assert.Equal(t, "unreleased", rel.Top())
	assert.Equal(t, "v1.2.0", ReleasesOf([]Migration{{Release: "v1.2.0"}, {Release: "v1.1.0"}}).Top())
	assert.Equal(t, "", ReleasesOf(nil).Top())
}

func TestAdjacencyAllowsTheNextReleaseAndRefusesTwo(t *testing.T) {
	rel := Releases{"v1.0.0", "v1.1.0", "v1.2.0", "v1.3.0"}
	rows := func(r string) []MigrationRow {
		return []MigrationRow{{Version: 1, Release: r, AppliedAt: time.Unix(1, 0)}}
	}
	plan := func(rs ...string) *MigrationPlan {
		var steps []Migration
		for _, r := range rs {
			steps = append(steps, Migration{Release: r})
		}
		return &MigrationPlan{Stores: []StorePlan{{Steps: steps}}}
	}
	assert.NoError(t, adjacency(rel, rows("v1.0.0"), plan("v1.1.0", "v1.1.0")), "the next release, two steps of it")
	assert.NoError(t, adjacency(rel, rows("v1.1.0"), plan("v1.1.0")), "the release it is at")
	assert.NoError(t, adjacency(rel, nil, plan("v1.3.0")), "an empty database begins at any release")
	err := adjacency(rel, rows("v1.0.0"), plan("v1.1.0", "v1.3.0"))
	require.Error(t, err)
	assert.True(t, HasCode(err, CodeMigrateSkipsRelease))
	assert.Contains(t, err.Error(), "v1.1.0, v1.2.0", "the releases between, in order")
}

func TestAnArchiveWriteHeaderIsPartOfTheChecksumOnlyWhenGiven(t *testing.T) {
	m := Migration{Store: "s", Version: 2, Name: "a", Kind: MigrationExpand, SQL: map[string]string{DriverSQLite: "SELECT 1;"}}
	none := m.Checksum()
	m.ArchiveWrite = 24
	with := m.Checksum()
	assert.NotEqual(t, none, with, "a migration that changes the write version is a different migration")
	m.ArchiveWrite = 0
	assert.Equal(t, none, m.Checksum(), "and one that names none checksums as before")
}
