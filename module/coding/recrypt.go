package coding

import "github.com/loaapp/arbor/domain"

// The classes the sealed store (module/coding/sealed) seals its columns
// under; the recrypt re-seals under the same, since the class is bound into
// the seal. tests/recrypt holds the two lists together.
const (
	recryptClassHostReason = "coding.host_reason"
	recryptClassSaveCause  = "coding.host_save_cause"
	recryptClassOwedCause  = "coding.owed_cause"
	recryptClassOutcome    = "coding.call_outcome"
	recryptClassPattern    = "coding.wait_pattern"
)

var _ domain.ModuleRecrypt = (*Module)(nil)

// RecryptTables implements domain.ModuleRecrypt. Every row the module seals
// names a session, and is sealed under that session's content scope (its
// origin partition's, else its partition's, else its app's), so every table
// is selected by the sessions of the scope. No column names a blob: the
// engines' outputs live under coding.Home and are named by no row of the
// module's.
func (m *Module) RecryptTables() []domain.SealedTable {
	bySession := func(scope domain.ScopeKey) (string, []any) {
		cond, args := domain.SessionContentWhere(scope)
		return "session IN (SELECT id FROM session WHERE " + cond + ")", args
	}
	text := func(class string) func(domain.RecryptRow, string) string {
		return func(_ domain.RecryptRow, path string) string {
			if path == "" {
				return class
			}
			return ""
		}
	}
	return []domain.SealedTable{
		{
			Name: "coding_workspace", Key: []domain.SealedKey{{Name: "actor"}}, Where: bySession,
			Columns: []domain.SealedColumn{
				{Name: "host_reason", Class: text(recryptClassHostReason)},
				{Name: "host_save_cause", Class: text(recryptClassSaveCause)},
			},
		},
		{
			// The key is a keyed digest of the command text the node never
			// stored (and the digest is a function of the scope's digest
			// key), so a replaced digest key cannot name these rows again:
			// the engine deletes the scope's rows then, and the next ask
			// makes one. Nothing in the row is sealed.
			Name: "coding_approval", Key: []domain.SealedKey{{Name: "session"}, {Name: "key"}}, Where: bySession,
			Unrehashable: true,
		},
		{
			// an outcome is one of two fixed words, or a sealed text
			Name: "coding_call", Key: []domain.SealedKey{{Name: "actor"}, {Name: "call_id"}}, Where: bySession,
			Columns: []domain.SealedColumn{{Name: "outcome", Class: text(recryptClassOutcome)}},
		},
		{
			Name: "coding_wait", Key: []domain.SealedKey{{Name: "id"}}, Where: bySession,
			Columns: []domain.SealedColumn{{Name: "pattern", Class: text(recryptClassPattern)}},
		},
		{
			Name: "coding_owed_destroy", Key: []domain.SealedKey{{Name: "backend"}, {Name: "handle"}}, Where: bySession,
			Columns: []domain.SealedColumn{{Name: "cause", Class: text(recryptClassOwedCause)}},
		},
	}
}
