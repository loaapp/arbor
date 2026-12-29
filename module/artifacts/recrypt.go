package artifacts

import "github.com/loaapp/arbor/domain"

// recryptClassPatch is the class module/artifacts/sealed seals a version's
// patch under; the recrypt re-seals under the same, since the class is bound
// into the seal. tests/recrypt holds the two together.
const recryptClassPatch = "artifacts.patch"

var _ domain.ModuleRecrypt = (*Module)(nil)

// RecryptTables implements domain.ModuleRecrypt: a version's patch (a JSON
// string holding one sealed text), sealed under the scope its instance lives
// in (a session key's session's content scope, a partition key's partition,
// else the app), and its ref, a clear name of a blob in the instance's home.
func (m *Module) RecryptTables() []domain.SealedTable {
	return []domain.SealedTable{{
		Name:  "artifacts_version",
		Key:   []domain.SealedKey{{Name: "app"}, {Name: "scope"}, {Name: "kind"}, {Name: "name"}, {Name: "version", Int: true}},
		Where: versionsOf,
		Columns: []domain.SealedColumn{
			{Name: "ref", Class: func(domain.RecryptRow, string) string { return "" },
				Homes: func(row domain.RecryptRow, _ domain.ScopeKey) []string {
					return []string{Home(row["app"], row["scope"])}
				}},
			{Name: "patch", Class: func(_ domain.RecryptRow, path string) string {
				if path == "" {
					return recryptClassPatch
				}
				return ""
			}, Homes: func(row domain.RecryptRow, _ domain.ScopeKey) []string {
				return []string{Home(row["app"], row["scope"])}
			}},
		},
	}}
}

// versionsOf selects the versions that may hold a patch sealed under scope:
// those of an instance whose key is a session's (or below it) of a session
// of the scope, and the partition's own, or the app's own.
func versionsOf(scope domain.ScopeKey) (string, []any) {
	cond, args := domain.SessionContentWhere(scope)
	sess := "(scope LIKE 'session:%' AND EXISTS (SELECT 1 FROM session s WHERE " + cond +
		" AND (artifacts_version.scope = 'session:' || s.id OR artifacts_version.scope LIKE 'session:' || s.id || '/%')))"
	if scope.Kind() == domain.ScopePartition {
		return "(" + sess + " OR (app = ? AND scope = ?))", append(args, scope.App(), scopePartitionKey+scope.Holder())
	}
	return "(" + sess + " OR (app = ? AND scope NOT LIKE 'session:%' AND scope NOT LIKE 'partition:%'))", append(args, scope.App())
}
