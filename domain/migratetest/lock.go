package migratetest

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// What CI holds the repository's two files of record to against the tree
// they were branched from (docs/2026-12-29-design-migrations.md §3 and §4):
// schema.lock, whose released lines never change, and the golden shapes
// under schema/shapes, which move only together with the migration that
// makes them. Pure functions of text: the root's test reads the files.

// LockEntry is one line of schema.lock.
type LockEntry struct {
	Store    string
	Version  int
	Name     string
	Kind     string
	Release  string
	Checksum string
}

// Unreleased is the release of a migration no tag carries yet.
const Unreleased = "unreleased"

func (e LockEntry) key() string { return e.Store + "/" + strconv.Itoa(e.Version) }

// ParseLock reads schema.lock: `store version name kind release checksum`
// a line, # comments and blank lines ignored.
func ParseLock(text string) ([]LockEntry, error) {
	var out []LockEntry
	seen := map[string]bool{}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		if len(f) != 6 {
			return nil, fmt.Errorf("schema.lock: %q is not `store version name kind release checksum`", l)
		}
		v, err := strconv.Atoi(f[1])
		if err != nil {
			return nil, fmt.Errorf("schema.lock: %q has no version number", l)
		}
		e := LockEntry{Store: f[0], Version: v, Name: f[2], Kind: f[3], Release: f[4], Checksum: f[5]}
		if seen[e.key()] {
			return nil, fmt.Errorf("schema.lock lists %s twice", e.key())
		}
		seen[e.key()] = true
		out = append(out, e)
	}
	return out, nil
}

// ReleasedLockChanges is every line of base whose release is a tag that cur
// no longer has, line for line: a released migration never changes, and a
// mistake in one is fixed by a new migration (design §3). An unreleased
// line may change or go, and cur may add lines.
func ReleasedLockChanges(base, cur []LockEntry) []string {
	have := map[string]LockEntry{}
	for _, e := range cur {
		have[e.key()] = e
	}
	var out []string
	for _, b := range base {
		if b.Release == Unreleased {
			continue
		}
		c, ok := have[b.key()]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s (%s) is released in %s and schema.lock no longer lists it", b.key(), b.Name, b.Release))
		case c != b:
			out = append(out, fmt.Sprintf("%s (%s) is released in %s and its line changed (checksum %.12s to %.12s, name %s to %s, kind %s to %s, release %s to %s): a mistake in a released migration is fixed by a new one",
				b.key(), b.Name, b.Release, b.Checksum, c.Checksum, b.Name, c.Name, b.Kind, c.Kind, b.Release, c.Release))
		}
	}
	return out
}

// ShapeFileName is the golden shape of a store's version on a driver, a
// file of schema/shapes.
func ShapeFileName(store, driver string, version int) string {
	return fmt.Sprintf("%s-%s-v%d.json", store, driver, version)
}

// ParseShapeFileName is ShapeFileName's inverse; ok is false for any other
// name.
func ParseShapeFileName(name string) (store, driver string, version int, ok bool) {
	base, found := strings.CutSuffix(name, ".json")
	if !found {
		return "", "", 0, false
	}
	i := strings.LastIndex(base, "-v")
	if i < 0 {
		return "", "", 0, false
	}
	v, err := strconv.Atoi(base[i+2:])
	if err != nil || v < 1 {
		return "", "", 0, false
	}
	head := base[:i]
	for _, d := range []string{"sqlite", "postgres"} {
		if s, ok := strings.CutSuffix(head, "-"+d); ok && s != "" {
			return s, d, v, true
		}
	}
	return "", "", 0, false
}

// ShapeChangesAgainstBase is every golden shape of base that cur changed or
// deleted without the right to: the shape of a released version never
// changes; the shape of an unreleased one moves only with its migration (its
// line in schema.lock changing), so an edit of a store's DDL that regenerated
// the golden file and left the migration alone is found, and with it the
// migration the edit forgot. base and cur map a file's name to its bytes.
func ShapeChangesAgainstBase(baseLock, curLock []LockEntry, base, cur map[string][]byte) []string {
	byKey := func(es []LockEntry) map[string]LockEntry {
		m := map[string]LockEntry{}
		for _, e := range es {
			m[e.key()] = e
		}
		return m
	}
	bl, cl := byKey(baseLock), byKey(curLock)
	names := make([]string, 0, len(base))
	for n := range base {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []string
	for _, n := range names {
		store, _, v, ok := ParseShapeFileName(n)
		if !ok {
			continue
		}
		k := store + "/" + strconv.Itoa(v)
		b, hadLine := bl[k]
		released := hadLine && b.Release != Unreleased
		got, present := cur[n]
		moved := !hadLine || cl[k].Checksum != b.Checksum
		switch {
		case present && string(got) == string(base[n]):
		case released:
			out = append(out, fmt.Sprintf("%s: the shape of %s is released in %s and never changes", n, k, b.Release))
		case !present && !moved:
			out = append(out, fmt.Sprintf("%s was deleted and its migration did not change", n))
		case !present:
			out = append(out, fmt.Sprintf("%s was deleted", n))
		case !moved:
			out = append(out, fmt.Sprintf("%s: its shape changed and its migration did not: a change to a store's DDL needs a migration (schema.lock's line for %s is as it was)", n, k))
		}
	}
	return out
}
