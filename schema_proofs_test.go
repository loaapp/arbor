package arbor

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
)

// ProofHistory is one store's history on one driver, as the proofs take it.
type ProofHistory struct {
	Store, Driver string
	// Head is the store's DDL, what a fresh database is made of.
	Head       string
	Migrations []domain.Migration
}

// ShapeBuilder makes databases on one driver and says their shape.
type ShapeBuilder interface {
	Driver() string
	// ShapeAt is the shape of a database made of the history's first n
	// migrations (the head DDL standing in for a baseline not cut yet).
	ShapeAt(t testing.TB, h ProofHistory, n int) migratetest.Shape
	// Bootstrap is the shape of a database made of the head DDL alone.
	Bootstrap(t testing.TB, h ProofHistory) migratetest.Shape
}

// Cut says whether the history's baseline is cut: its text for the driver
// holds statements. Until wave M8 every store's is a marker (a comment: the
// store's own create is still what a database is made of), so version 1's
// shape is the head's and no golden shape of it is kept; a version above 1
// is always real, and has its golden shape from the day it is added.
func (h ProofHistory) Cut() bool {
	return len(domain.SplitStatements(h.Migrations[0].SQL[h.Driver])) > 0
}

// ProveHistory is proofs 1 and 2 of design §4 for one history on one driver:
//
//  1. the golden shape of each version (schema/shapes, a map by file name)
//     is what a database made of the history up to that version has; with
//     write set, it is written instead of read (ARBOR_WRITE_SHAPES);
//  2. the database at the history's last version has the shape of a fresh
//     one made of the head DDL, and each version's database is the one
//     before it plus that migration (the databases are made by applying the
//     history's first n migrations, so version n is version n-1's database
//     plus migration n), so a change to the DDL that forgot its migration,
//     and a migration the DDL does not hold, are both found.
//
// It returns what is wrong, in order; empty when the history is proven.
func ProveHistory(t testing.TB, b ShapeBuilder, h ProofHistory, golden map[string][]byte, write func(name string, doc []byte)) []string {
	t.Helper()
	var out []string
	n := len(h.Migrations)
	head := b.Bootstrap(t, h)
	for v := 1; v <= n; v++ {
		shape := b.ShapeAt(t, h, v)
		name := migratetest.ShapeFileName(h.Store, h.Driver, v)
		doc, have := golden[name]
		switch {
		case v == 1 && !h.Cut():
			if have {
				out = append(out, fmt.Sprintf("%s: the baseline of %s is not cut (its migration is a marker): its shape is the head DDL's until then, and no golden shape of it is kept; delete the file", name, h.Store))
			}
		case write != nil:
			write(name, shape.JSON())
		case !have:
			out = append(out, fmt.Sprintf("%s: version %d of %s has no golden shape; ARBOR_WRITE_SHAPES=1 go test -run TestMigrationsEqualBootstrap . (and with -tags integration for postgres) writes it", name, v, h.Store))
		default:
			want, err := migratetest.ParseShape(doc)
			if err != nil {
				out = append(out, fmt.Sprintf("%s: %v", name, err))
				break
			}
			if diffs := migratetest.DiffShapes(want, shape); len(diffs) > 0 {
				out = append(out, fmt.Sprintf("%s: the database at version %d of %s is not its golden shape:\n  %s", name, v, h.Store, strings.Join(diffs, "\n  ")))
			} else if string(doc) != string(shape.JSON()) {
				out = append(out, fmt.Sprintf("%s is not in the form the writer makes (ARBOR_WRITE_SHAPES=1 writes it)", name))
			}
		}
		if v == n {
			if diffs := migratetest.DiffShapes(head, shape); len(diffs) > 0 {
				out = append(out, fmt.Sprintf("%s's history ends at version %d and its database is not what the head DDL makes (a change to the DDL needs its migration, and a migration its DDL):\n  %s", h.Store, n, strings.Join(diffs, "\n  ")))
			}
		}
	}
	for _, name := range sortedNames(golden) {
		if s, d, v, ok := migratetest.ParseShapeFileName(name); ok && s == h.Store && d == h.Driver && v > n {
			out = append(out, fmt.Sprintf("%s: golden shape of version %d, and %s's history ends at version %d", name, v, h.Store, n))
		}
	}
	return out
}

type proofClock struct{}

func (proofClock) Now() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) }

// realHistories is every store's history on a driver.
func realHistories(driver string) []ProofHistory {
	var out []ProofHistory
	for _, s := range schemaStores() {
		ms, err := s.migrations()
		if err != nil {
			panic(err)
		}
		head := s.sqlite()
		if driver == domain.DriverPostgres {
			head = s.postgres()
		}
		out = append(out, ProofHistory{Store: s.name, Driver: driver, Head: head, Migrations: ms})
	}
	return out
}
