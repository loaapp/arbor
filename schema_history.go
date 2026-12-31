package arbor

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Every store's migrations (docs/2026-12-29-design-migrations.md §3, §10,
// wave M3). Each store's two driver packages export Migrations() beside
// Schema(); the root merges them, orders the stores and keeps schema.lock,
// the file the owner approves.
//
// Before the baseline (wave M8) each store lists one migration, version 1,
// the baseline, and its text is a marker: the store's own create (Schema())
// is still what a database is made of, so the step is recorded by the
// bootstrap of an empty database (domain.Migrator.Record) and by `arbor
// admin migrate`, and runs nothing. A schema change of that period follows
// CLAUDE.md's "No backwards compatibility" (the head DDL changes, the
// database is deleted); it adds no migration and moves no line of
// schema.lock. A new store lists its own baseline and a line in schema.lock.

// migrations is the store's history, both drivers' lists merged into one.
func (s schemaStore) migrations() ([]domain.Migration, error) {
	var lists [][]domain.Migration
	for _, f := range []func() []domain.Migration{s.sqliteMigrations, s.postgresMigrations} {
		if f == nil {
			lists = append(lists, nil)
			continue
		}
		lists = append(lists, f())
	}
	ms, err := domain.MergeMigrations(lists...)
	if err != nil {
		return nil, fmt.Errorf("store %s: %w", s.name, err)
	}
	return ms, nil
}

// schemaMigrations is every store's migrations in the order they are
// applied: the secret plane first (a data step that seals needs the keys it
// keeps; nothing else orders the stores, since no store's tables reference
// another's), then the others in schemaStores' order. A defect of a store's
// list is the build's, and the tests of this file catch it.
func schemaMigrations() []domain.Migration {
	stores := schemaStores()
	ordered := make([]schemaStore, 0, len(stores))
	for _, s := range stores {
		if s.name == "secrets" {
			ordered = append(ordered, s)
		}
	}
	for _, s := range stores {
		if s.name != "secrets" {
			ordered = append(ordered, s)
		}
	}
	var out []domain.Migration
	for _, s := range ordered {
		ms, err := s.migrations()
		if err != nil {
			panic(err)
		}
		out = append(out, ms...)
	}
	return out
}

// historyProblems says what is wrong with the stores' lists: a store that
// creates tables and lists no migration, two drivers that disagree, a list
// that is not a history (a gap, a missing driver's SQL) or that does not
// begin with the baseline as version 1. Empty when every store is sound.
func historyProblems(stores []schemaStore) []string {
	var out []string
	for _, s := range stores {
		ms, err := s.migrations()
		if err != nil {
			out = append(out, err.Error())
			continue
		}
		tables := strings.Contains(strings.ToUpper(s.sqlite()), "CREATE TABLE") || strings.Contains(strings.ToUpper(s.postgres()), "CREATE TABLE")
		if len(ms) == 0 {
			if tables {
				out = append(out, fmt.Sprintf("store %s creates tables and lists no migration: export Migrations() beside Schema() in both drivers' packages, with a baseline as version 1", s.name))
			}
			continue
		}
		if err := domain.ValidateMigrations(ms); err != nil {
			out = append(out, fmt.Sprintf("store %s: %v", s.name, err))
			continue
		}
		for _, m := range ms {
			if m.Store != s.name {
				out = append(out, fmt.Sprintf("store %s lists a migration for %s", s.name, m.Store))
			}
		}
		if ms[0].Kind != domain.MigrationBaseline {
			out = append(out, fmt.Sprintf("store %s: version 1 is %s, not the baseline", s.name, ms[0].Kind))
		}
	}
	return out
}

const lockHeader = `# schema.lock: every migration of every store, in the order they are applied
# (docs/2026-12-29-design-migrations.md §3). The owner approves this file: a pull
# request that adds or changes a migration changes it, and .github/CODEOWNERS names
# the owner for it. A line never changes once its release is a tag.
# Regenerate: ARBOR_WRITE_LOCK=1 go test -run TestSchemaLockIsWhatTheStoresList .
# store version name kind release checksum
`

// lockText is schema.lock for a history.
func lockText(ms []domain.Migration) string {
	var b strings.Builder
	b.WriteString(lockHeader)
	for _, m := range ms {
		fmt.Fprintf(&b, "%s %d %s %s %s %s\n", m.Store, m.Version, m.Name, m.Kind, lockRelease(m.Release), m.Checksum())
	}
	return b.String()
}

func lockRelease(r string) string {
	if r == "" {
		return "unreleased"
	}
	return r
}

// lockProblems says where lock and the stores' history disagree: a migration
// the lock does not list, a line no store lists, and a checksum, name, kind
// or release that differs. Empty when they agree.
func lockProblems(lock string, ms []domain.Migration) []string {
	type line struct{ name, kind, release, checksum string }
	have := map[string]line{}
	var keys []string
	var out []string
	for _, l := range strings.Split(lock, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		if len(f) != 6 {
			out = append(out, fmt.Sprintf("schema.lock: %q is not `store version name kind release checksum`", l))
			continue
		}
		if _, err := strconv.Atoi(f[1]); err != nil {
			out = append(out, fmt.Sprintf("schema.lock: %q has no version number", l))
			continue
		}
		k := f[0] + "/" + f[1]
		if _, dup := have[k]; dup {
			out = append(out, fmt.Sprintf("schema.lock lists %s twice", k))
		}
		have[k] = line{f[2], f[3], f[4], f[5]}
		keys = append(keys, k)
	}
	seen := map[string]bool{}
	for _, m := range ms {
		k := m.Store + "/" + strconv.Itoa(m.Version)
		seen[k] = true
		l, ok := have[k]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s (%s) is not in schema.lock", k, m.Name))
		case l.checksum != m.Checksum():
			out = append(out, fmt.Sprintf("%s (%s): its checksum is %.12s and schema.lock has %.12s: a migration changed, and a released one never does", k, m.Name, m.Checksum(), l.checksum))
		case l.name != m.Name || l.kind != string(m.Kind):
			out = append(out, fmt.Sprintf("%s: schema.lock has %s %s and the store lists %s %s", k, l.name, l.kind, m.Name, m.Kind))
		case l.release != lockRelease(m.Release):
			out = append(out, fmt.Sprintf("%s (%s): schema.lock says release %s and the migration says %s", k, m.Name, l.release, lockRelease(m.Release)))
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !seen[k] {
			out = append(out, fmt.Sprintf("schema.lock lists %s, which no store lists", k))
		}
	}
	return out
}
