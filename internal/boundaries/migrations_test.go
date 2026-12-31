package boundaries

import (
	"go/ast"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The migration path's rules (docs/2026-12-29-design-migrations.md §3, §10):
// every SQL store exports its migrations beside its Schema(), a migration
// package reaches nothing but domain, and the owner is named for the lock and
// every migrations directory.

// TestEveryStoreExportsMigrations fails when a SQL store (a package under
// store/sqlite or store/postgres that creates tables) has no Migrations()
// beside its Schema(), or no migrations/0001_baseline.<driver>.sql. The root
// lists the exports (schemaStores) and its own tests refuse a store whose
// list is empty or whose drivers disagree; this is the source-level half, so
// a new store cannot be left out of either.
func TestEveryStoreExportsMigrations(t *testing.T) {
	_, files := parseModule(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	stores := map[string]bool{"store/sqlite": true, "store/postgres": true}
	for _, gf := range files {
		if !storeDir.MatchString(gf.dir) {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(gf.dir), "schema.sql")); err == nil {
			stores[gf.dir] = true
		}
	}
	if len(stores) < 22 {
		t.Fatalf("found only %d SQL stores, the walk is wrong: %v", len(stores), sorted(stores))
	}
	exports := map[string]bool{}
	for _, gf := range files {
		if gf.test || !stores[gf.dir] {
			continue
		}
		for _, d := range gf.f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "Migrations" {
				exports[gf.dir] = true
			}
		}
	}
	for dir := range stores {
		if !exports[dir] {
			t.Errorf("%s creates tables and exports no Migrations() beside its Schema() (docs/2026-12-29-design-migrations.md §3)", dir)
		}
		driver := dir[strings.LastIndex(dir, "/")+1:]
		first := filepath.Join(root, filepath.FromSlash(dir), "migrations", "0001_baseline."+driver+".sql")
		if _, err := os.Stat(first); err != nil {
			t.Errorf("%s: no %s (every store's first migration is its baseline)", dir, filepath.ToSlash(strings.TrimPrefix(first, root+string(filepath.Separator))))
		}
	}
}

// TestMigrationPackagesImportOnlyDomain fails when the file that exports a
// store's Migrations() imports anything of ours but domain (§10: a module's
// migrations touch only that module's tables and import domain only; the
// type lives in domain for that reason).
func TestMigrationPackagesImportOnlyDomain(t *testing.T) {
	_, files := parseModule(t)
	n := 0
	for _, gf := range files {
		if gf.test || !storeDir.MatchString(gf.dir) || filepath.Base(gf.rel) != "migration_list.go" {
			continue
		}
		n++
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(p, module+"/") && p != module+"/domain" {
				t.Errorf("%s imports %s: a store's migration list imports domain only", gf.rel, p)
			}
		}
	}
	if n < 22 {
		t.Fatalf("found %d migration_list.go files, want one per store and driver (22)", n)
	}
}

// TestTheOwnerIsNamedForTheLockAndEveryMigrationsDirectory fails when
// .github/CODEOWNERS does not cover schema.lock and every migrations/
// directory: the pull request that adds or changes a migration needs the
// owner's review (§3), and this is the one place the repository asks for one.
func TestTheOwnerIsNamedForTheLockAndEveryMigrationsDirectory(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".github", "CODEOWNERS"))
	if err != nil {
		t.Fatalf("no .github/CODEOWNERS: %v", err)
	}
	owned := map[string][]string{} // pattern -> owners
	for _, l := range strings.Split(string(raw), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		owned[f[0]] = f[1:]
	}
	for _, pattern := range []string{"/schema.lock", "migrations/"} {
		owners, ok := owned[pattern]
		if !ok || len(owners) == 0 {
			t.Errorf(".github/CODEOWNERS names no owner for %s", pattern)
			continue
		}
		for _, o := range owners {
			if !strings.HasPrefix(o, "@") {
				t.Errorf(".github/CODEOWNERS: %s has the owner %q, which is not a GitHub login (@name)", pattern, o)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(root, "schema.lock")); err != nil {
		t.Errorf("schema.lock is not at the repository root: %v", err)
	}
	// every migrations directory is one the pattern "migrations/" covers: it
	// matches a directory of that name at any depth, so the walk proves no
	// store keeps its files under another name
	found := 0
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == "node_modules" || (strings.HasPrefix(d.Name(), ".") && path != root)) {
			return filepath.SkipDir
		}
		isMigration := strings.HasSuffix(d.Name(), ".sqlite.sql") || strings.HasSuffix(d.Name(), ".postgres.sql")
		if !d.IsDir() && isMigration {
			found++
			if filepath.Base(filepath.Dir(path)) != "migrations" {
				t.Errorf("%s is a migration outside a migrations/ directory, which CODEOWNERS would not cover", path)
			}
		}
		return nil
	})
	if found < 22 {
		t.Errorf("found %d migration files, want at least one per store and driver (22)", found)
	}
}
