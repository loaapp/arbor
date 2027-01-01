package domain

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// A store's migrations are files beside its Schema()
// (docs/2026-12-29-design-migrations.md §3): migrations/NNNN_<name>.<driver>.sql
// in the package of the driver, embedded there and read by MigrationFiles
// into the list the package exports as Migrations(). The root merges the
// two drivers' lists of a store (MergeMigrations).
//
// A file's leading comment lines are its header:
//
//	-- kind: baseline | expand | contract | data     (required)
//	-- release: v1.2.0                               (the schema release that introduced it)
//	-- floor: v1.1.0                                 (the oldest release that still works on it)
//	-- transactional: false                          (a step that cannot run in a transaction)
//	-- archive-write: 24                             (the archive format version the nodes write from here on)
//
// The whole file, header included, is the step's SQL and so what its
// checksum covers: a changed word anywhere is an edited migration.

var migrationFile = regexp.MustCompile(`^(\d{4})_([a-z0-9][a-z0-9_]*)\.(sqlite|postgres)\.sql$`)

// MigrationFiles reads the migrations of one store for one driver from the
// files at the root of fsys, in version order. Every defect is an internal
// error: it is the build's, not a database's. A store with no file lists
// none, which the root's tests refuse for a store that has tables.
func MigrationFiles(store, driver string, fsys fs.FS) ([]Migration, error) {
	if driver != DriverSQLite && driver != DriverPostgres {
		return nil, Internal(fmt.Sprintf("migrations of %s: no driver %q", store, driver), nil)
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, Internal("migrations of "+store+": read the directory", err)
	}
	var out []Migration
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		g := migrationFile.FindStringSubmatch(e.Name())
		if g == nil {
			if strings.HasSuffix(e.Name(), ".sql") {
				return nil, Internal(fmt.Sprintf("migrations of %s: %s is not NNNN_name.<driver>.sql", store, e.Name()), nil)
			}
			continue
		}
		if g[3] != driver {
			continue
		}
		body, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, Internal("migrations of "+store+": read "+e.Name(), err)
		}
		v, _ := strconv.Atoi(g[1])
		m := Migration{Store: store, Version: v, Name: g[2], SQL: map[string]string{driver: string(body)}}
		if err := readMigrationHeader(&m, string(body)); err != nil {
			return nil, Internal(fmt.Sprintf("migrations of %s: %s: %s", store, e.Name(), err), nil)
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	for i, m := range out {
		if m.Version != i+1 {
			return nil, Internal(fmt.Sprintf("migrations of %s (%s): version %d follows version %d: a gap or a repeat", store, driver, m.Version, i), nil)
		}
	}
	return out, nil
}

func readMigrationHeader(m *Migration, body string) error {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "--") {
			break
		}
		key, val, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "--")), ":")
		if !ok {
			continue // a comment, not a header line
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		switch key {
		case "kind":
			m.Kind = MigrationKind(val)
		case "release":
			m.Release = val
		case "floor":
			m.Floor = val
		case "archive-write":
			n, err := strconv.Atoi(val)
			if err != nil || n <= 0 {
				return fmt.Errorf("header %q: archive-write is the archive format version, a number", line)
			}
			m.ArchiveWrite = n
		case "transactional":
			switch val {
			case "true":
			case "false":
				m.NonTransactional = true
			default:
				return fmt.Errorf("header %q: transactional is true or false", line)
			}
		default:
			if isHeaderWord(key) {
				return fmt.Errorf("unknown header %q", key)
			}
		}
	}
	switch m.Kind {
	case MigrationBaseline, MigrationExpand, MigrationContract, MigrationData:
		return nil
	case "":
		return fmt.Errorf("no `-- kind:` header")
	}
	return fmt.Errorf("unknown kind %q", m.Kind)
}

// isHeaderWord tells a header line ("-- flavour: odd") from prose that has
// a colon in it ("-- the baseline: nothing yet"): a header's key is one
// lower-case word.
func isHeaderWord(key string) bool {
	if key == "" {
		return false
	}
	for _, r := range key {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// MergeMigrations joins the lists two drivers of one store export into one,
// each migration carrying both drivers' SQL. The lists must agree on every
// version's name, kind, release, floor and transaction: a migration the
// drivers disagree on is a defect of the build, and the failure the
// contract suites exist to prevent.
func MergeMigrations(lists ...[]Migration) ([]Migration, error) {
	if len(lists) == 0 {
		return nil, nil
	}
	out := make([]Migration, len(lists[0]))
	for i, m := range lists[0] {
		out[i] = m
		out[i].SQL = map[string]string{}
		for d, s := range m.SQL {
			out[i].SQL[d] = s
		}
	}
	for _, l := range lists[1:] {
		if len(l) != len(out) {
			return nil, Internal(fmt.Sprintf("migrations: one driver lists %d and another %d: both drivers are required for every migration", len(out), len(l)), nil)
		}
		for i, m := range l {
			o := &out[i]
			if m.Store != o.Store || m.Version != o.Version || m.Name != o.Name || m.Kind != o.Kind ||
				m.Release != o.Release || m.Floor != o.Floor || m.NonTransactional != o.NonTransactional || m.ArchiveWrite != o.ArchiveWrite {
				return nil, Internal(fmt.Sprintf("migration %s/%d: the drivers disagree (%s %s %s vs %s %s %s)", o.Store, o.Version, o.Name, o.Kind, o.Release, m.Name, m.Kind, m.Release), nil)
			}
			for d, s := range m.SQL {
				o.SQL[d] = s
			}
		}
	}
	return out, nil
}

// Record is the bootstrap of an empty database: the version table made, and
// every migration of the binary's list recorded as applied under its own
// checksum, none of its SQL run, since the head DDL (the stores' own create)
// is what the tables are made of (design §2: a new install never replays
// history). It is the one write a node makes to the version table, only on a
// database it has just created, and so takes no lock: nothing else has the
// file yet. A database that holds any version row is not empty (an internal
// error: the caller asked for the wrong thing).
func (m *Migrator) Record(ctx context.Context, ms []Migration) (*MigrationReport, error) {
	if err := ValidateMigrations(ms); err != nil {
		return nil, err
	}
	if err := m.backend.Ensure(ctx); err != nil {
		return nil, err
	}
	rows, _, err := m.backend.Rows(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		return nil, Internal("migration: the database already holds version rows; only an empty database is bootstrapped", nil)
	}
	report := &MigrationReport{}
	for _, mig := range ms {
		now := m.clock.Now()
		row := MigrationRow{
			Store: mig.Store, Version: mig.Version, Name: mig.Name, Checksum: mig.Checksum(),
			Kind: mig.Kind, Floor: mig.Floor, Release: mig.Release,
			StartedAt: now, AppliedAt: now, Binary: m.binary,
		}
		// a step with no SQL and no data: the row alone
		bare := mig
		bare.SQL, bare.Data, bare.NonTransactional = nil, nil, false
		if err := m.backend.Apply(ctx, MigrationStep{
			Migration: bare, Row: row,
			Timeouts: MigrationTimeouts{Lock: m.opts.LockTimeout, Statement: m.opts.StatementTimeout},
			Now:      m.clock.Now,
		}); err != nil {
			return report, fmt.Errorf("record %s %d %s: %w", mig.Store, mig.Version, mig.Name, err)
		}
		report.Applied = append(report.Applied, row)
	}
	if err := m.syncArchiveWrite(ctx, ms, report.Applied); err != nil {
		return report, err
	}
	seen := map[string]bool{}
	for _, mig := range ms {
		if seen[mig.Store] {
			continue
		}
		seen[mig.Store] = true
		n := 0
		for _, o := range ms {
			if o.Store == mig.Store {
				n++
			}
		}
		report.Stores = append(report.Stores, StoreVersion{Store: mig.Store, Found: n, Wanted: n})
	}
	return report, nil
}
