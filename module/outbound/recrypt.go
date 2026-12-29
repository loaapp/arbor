package outbound

import "github.com/loaapp/arbor/domain"

// The classes the module's columns are sealed under (the sealed codec's
// package, module/outbound/sealed, writes them; the recrypt reads them).
const (
	ClassTarget = "outbound.target"
	ClassError  = "outbound.error"
)

var _ domain.ModuleRecrypt = (*Module)(nil)

func targetClass(domain.RecryptRow, string) string { return ClassTarget }
func errorClass(domain.RecryptRow, string) string  { return ClassError }

// RecryptTables implements domain.ModuleRecrypt: what the module keeps
// sealed at rest. A cursor's target (its URL member holds the one sealed
// text of the target's literals) is sealed under its session's content
// scope; its last error, and an attempt's error (the attempt names no app,
// its cursor does), under the app's scope.
func (m *Module) RecryptTables() []domain.SealedTable {
	return []domain.SealedTable{
		{
			Name:  "outbound_cursor",
			Key:   []domain.SealedKey{{Name: "session_id"}, {Name: "ingress"}},
			Extra: []string{"app"},
			Where: func(scope domain.ScopeKey) (string, []any) {
				cond, args := domain.SessionContentWhere(scope)
				in := "session_id IN (SELECT id FROM session WHERE " + cond + ")"
				if scope.Kind() == domain.ScopePartition {
					return in, args
				}
				return "(app = ? OR " + in + ")", append([]any{scope.App()}, args...)
			},
			Columns: []domain.SealedColumn{
				{Name: "target", Type: domain.ColumnJSONB, Class: targetClass},
				{Name: "last_error", Class: errorClass},
			},
		},
		{
			Name: "outbound_attempt",
			Key:  []domain.SealedKey{{Name: "id", Int: true}},
			Where: func(scope domain.ScopeKey) (string, []any) {
				if scope.Kind() != domain.ScopeApp {
					return "1 = 0", nil
				}
				return "EXISTS (SELECT 1 FROM outbound_cursor c WHERE c.session_id = outbound_attempt.session_id AND c.ingress = outbound_attempt.ingress AND c.app = ?)", []any{scope.App()}
			},
			Columns: []domain.SealedColumn{{Name: "error", Class: errorClass}},
		},
	}
}
