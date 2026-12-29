package schedules

import "github.com/loaapp/arbor/domain"

// ClassError is the class a run's and a firing's error text is sealed under
// (the sealed codec's package, module/schedules/sealed, writes it).
const ClassError = "schedules.error"

var _ domain.ModuleRecrypt = (*Module)(nil)

func errorClass(domain.RecryptRow, string) string { return ClassError }

// byRowScope selects the rows whose error is sealed under scope: a row that
// names a session is sealed under that session's content scope, else under
// its app's (the schedule keeps no partition of its own).
func byRowScope(appCol, sessionCol string) func(domain.ScopeKey) (string, []any) {
	return func(scope domain.ScopeKey) (string, []any) {
		cond, args := domain.SessionContentWhere(scope)
		in := sessionCol + " IN (SELECT id FROM session WHERE " + cond + ")"
		if scope.Kind() == domain.ScopePartition {
			return in, args
		}
		return "((" + sessionCol + " = '' AND " + appCol + " = ?) OR " + in + ")", append([]any{scope.App()}, args...)
	}
}

// RecryptTables implements domain.ModuleRecrypt: the error text of a run's
// latest firing and of each firing in the log.
func (m *Module) RecryptTables() []domain.SealedTable {
	return []domain.SealedTable{
		{
			Name:    "schedules_run",
			Key:     []domain.SealedKey{{Name: "app"}, {Name: "name"}},
			Extra:   []string{"last_session"},
			Where:   byRowScope("app", "last_session"),
			Columns: []domain.SealedColumn{{Name: "last_error", Class: errorClass}},
		},
		{
			Name:    "schedules_firing",
			Key:     []domain.SealedKey{{Name: "id", Int: true}},
			Extra:   []string{"app", "session"},
			Where:   byRowScope("app", "session"),
			Columns: []domain.SealedColumn{{Name: "error", Class: errorClass}},
		},
	}
}
