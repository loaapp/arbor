package quality

import (
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The prefix every document's class begins with, as module/quality/sealed
// seals it: "quality.doc:<kind>:<id>", the id being what the kind's row is
// named by; a member sealed where it stands adds "#<member>". The recrypt
// re-seals under the same class, since it is bound into the seal;
// tests/recrypt holds the two together.
const recryptDoc = "quality.doc:"

var _ domain.ModuleRecrypt = (*Module)(nil)

// RecryptTables implements domain.ModuleRecrypt: the cases, runs, replays,
// grades and matches, each a JSON document (the doc column) with a clear
// head beside the sealed whole in "$enc". Evals, benchmarks, experiments,
// monitors, follows and counters are operator-authored and stay clear.
//
// A row is sealed under the scope its own clear members name (the app of the
// row, and the partition its case's origin, its probe's origin, or its own
// column names; none: the app's), so each table is selected by those
// columns. A case's and a probe run's doc names its prefix file by digest,
// a blob of the prefix home of the origin's partition (Home): the doc column
// and the case's prefix column follow it when the digest key is replaced.
func (m *Module) RecryptTables() []domain.SealedTable {
	// byPartition selects the rows of app whose partition column names the
	// scope's partition (the app scope: none).
	byPartition := func(col string) func(domain.ScopeKey) (string, []any) {
		return func(scope domain.ScopeKey) (string, []any) {
			if scope.Kind() == domain.ScopePartition {
				return "app = ? AND " + col + " = ?", []any{scope.App(), scope.Holder()}
			}
			return "app = ? AND " + col + " = ''", []any{scope.App()}
		}
	}
	// A document's class at a path of the column: the sealed whole, or a
	// member sealed where it stands ("summary", "error", each value of
	// "resolutions").
	docClass := func(base func(domain.RecryptRow) string, inPlace bool) func(domain.RecryptRow, string) string {
		return func(row domain.RecryptRow, path string) string {
			switch {
			case path == "$enc":
				return base(row)
			case !inPlace:
				return ""
			case path == "summary" || path == "error":
				return base(row) + "#" + path
			case strings.HasPrefix(path, "resolutions."):
				return base(row) + "#resolutions"
			}
			return ""
		}
	}
	home := func(app, partition string) func(domain.RecryptRow, domain.ScopeKey) []string {
		return func(row domain.RecryptRow, _ domain.ScopeKey) []string {
			return []string{Home(row[app], row[partition])}
		}
	}
	kind := func(k, id string) func(domain.RecryptRow) string {
		return func(row domain.RecryptRow) string { return recryptDoc + k + ":" + row[id] }
	}
	clear := func(domain.RecryptRow, string) string { return "" }
	return []domain.SealedTable{
		{
			Name: "quality_case", Key: []domain.SealedKey{{Name: "app"}, {Name: "id"}}, Extra: []string{"origin_partition"},
			Where: byPartition("origin_partition"),
			Columns: []domain.SealedColumn{
				// the prefix's digest, in the clear, naming a blob of the origin's home
				{Name: "prefix", Class: clear, Homes: home("app", "origin_partition")},
				{Name: "doc", Class: docClass(kind("case", "id"), false), Homes: home("app", "origin_partition")},
			},
		},
		{
			Name: "quality_run", Key: []domain.SealedKey{{Name: "id"}}, Extra: []string{"app", "probe_origin_partition"},
			Where: byPartition("probe_origin_partition"),
			Columns: []domain.SealedColumn{
				{Name: "doc", Class: docClass(kind("run", "id"), true), Homes: home("app", "probe_origin_partition")},
			},
		},
		{
			// A replay names no app or partition of its own (they are in its
			// doc's clear head, never a column), and its scope is its case's
			// origin partition: every replay of a run of the app may hold it.
			Name: "quality_replay", Key: []domain.SealedKey{{Name: "run"}, {Name: "case_id"}, {Name: "arm"}},
			Where: func(scope domain.ScopeKey) (string, []any) {
				return "run IN (SELECT id FROM quality_run WHERE app = ?)", []any{scope.App()}
			},
			Columns: []domain.SealedColumn{
				{Name: "doc", Class: docClass(func(row domain.RecryptRow) string {
					return recryptDoc + "replay:" + row["run"] + "/" + row["case_id"] + "/" + row["arm"]
				}, false)},
			},
		},
		{
			Name: "quality_grade", Key: []domain.SealedKey{{Name: "app"}, {Name: "eval"}, {Name: "gkey"}},
			Where: byPartition("partition"),
			Columns: []domain.SealedColumn{
				{Name: "doc", Class: docClass(func(row domain.RecryptRow) string {
					return recryptDoc + "grade:" + row["app"] + "/" + row["eval"] + "/" + row["gkey"]
				}, false)},
			},
		},
		{
			Name: "quality_match", Key: []domain.SealedKey{{Name: "app"}, {Name: "mkey"}},
			Where: byPartition("partition"),
			Columns: []domain.SealedColumn{
				{Name: "doc", Class: docClass(func(row domain.RecryptRow) string {
					return recryptDoc + "match:" + row["app"] + "/" + row["mkey"]
				}, false)},
			},
		},
	}
}
