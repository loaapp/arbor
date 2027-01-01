package migratetest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// Shape is the document a store's version is pinned by (design §4, proof
// 1): what the schema check compares, in a form a person reads in a diff and
// CI compares byte for byte. The root builds it with the functions the
// check itself uses (sqliteShape, postgresShape and their siblings), so a
// change the check can see is a change the document shows. What it holds:
//
//   - Tables: each table's columns, a column's signature its type and
//     whether it is NOT NULL.
//   - Indexes: each index by name, its table and its definition.
//   - Views: each view's definition.
//   - Routines (Postgres): each routine the kernel's procedures file makes,
//     by name and argument types, its signature only (kind, input
//     parameters, result): a body is the release's to improve under a
//     signature it keeps (design §6, the routine rules), so the shape does
//     not pin it.
//   - Defs: what a table is made of beyond its columns' types: on SQLite
//     each table's statement, normalised; on Postgres each default,
//     constraint, sequence and the like by kind, table and name.
type Shape struct {
	Driver   string                       `json:"driver"`
	Tables   map[string]map[string]string `json:"tables"`
	Indexes  map[string]string            `json:"indexes"`
	Views    map[string]string            `json:"views"`
	Routines map[string]string            `json:"routines"`
	Defs     map[string]string            `json:"defs"`
}

// NewShape is an empty shape of a driver.
func NewShape(driver string) Shape {
	return Shape{Driver: driver, Tables: map[string]map[string]string{}, Indexes: map[string]string{}, Views: map[string]string{}, Routines: map[string]string{}, Defs: map[string]string{}}
}

// JSON is the document, indented, keys sorted, one newline at the end.
func (s Shape) JSON() []byte {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		panic(err) // maps of strings
	}
	return append(b, '\n')
}

// ParseShape reads a document JSON wrote; an unknown member is refused.
func ParseShape(b []byte) (Shape, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	s := NewShape("")
	if err := dec.Decode(&s); err != nil {
		return Shape{}, fmt.Errorf("a shape document: %w", err)
	}
	return s, nil
}

// DiffShapes says how have differs from want, a line for each table,
// column, index, view and definition missing, extra or unlike, in a fixed
// order. Empty when they are equal.
func DiffShapes(want, have Shape) []string {
	var out []string
	if want.Driver != have.Driver {
		out = append(out, fmt.Sprintf("driver: %s, expected %s", have.Driver, want.Driver))
	}
	for _, t := range sortedKeys(want.Tables, have.Tables) {
		w, wok := want.Tables[t]
		h, hok := have.Tables[t]
		switch {
		case !hok:
			out = append(out, "table "+t+" is missing")
		case !wok:
			out = append(out, "table "+t+" is not expected")
		default:
			for _, c := range sortedKeys(w, h) {
				switch wc, hc := w[c], h[c]; {
				case !has(h, c):
					out = append(out, fmt.Sprintf("column %s.%s (%s) is missing", t, c, wc))
				case !has(w, c):
					out = append(out, fmt.Sprintf("column %s.%s (%s) is not expected", t, c, hc))
				case wc != hc:
					out = append(out, fmt.Sprintf("column %s.%s is %s, expected %s", t, c, hc, wc))
				}
			}
		}
	}
	out = append(out, diffMap("index", want.Indexes, have.Indexes)...)
	out = append(out, diffMap("view", want.Views, have.Views)...)
	out = append(out, diffMap("routine", want.Routines, have.Routines)...)
	out = append(out, diffMap("definition", want.Defs, have.Defs)...)
	return out
}

func diffMap(what string, want, have map[string]string) []string {
	var out []string
	for _, k := range sortedKeys(want, have) {
		switch w, h := want[k], have[k]; {
		case !has(have, k):
			out = append(out, fmt.Sprintf("%s %s is missing", what, k))
		case !has(want, k):
			out = append(out, fmt.Sprintf("%s %s is not expected", what, k))
		case w != h:
			out = append(out, fmt.Sprintf("%s %s differs:\n    expected %s\n    found    %s", what, k, excerpt(w), excerpt(h)))
		}
	}
	return out
}

func has[V any](m map[string]V, k string) bool { _, ok := m[k]; return ok }

func excerpt(s string) string {
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}

func sortedKeys[V any](a, b map[string]V) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range []map[string]V{a, b} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}
