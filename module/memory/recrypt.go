package memory

import "github.com/loaapp/arbor/domain"

// The classes the sealed store (module/memory/sealed) seals the note's text
// and the call's request digest under; the recrypt re-seals under the same,
// since the class is bound into the seal. module/memory/sealed's tests and
// tests/recrypt hold the two together.
const (
	recryptClassDescription = "memory.note.description"
	recryptClassBody        = "memory.note.body"
	recryptClassCallDigest  = "memory.call.digest"
)

var _ domain.ModuleRecrypt = (*Module)(nil)

// RecryptTables implements domain.ModuleRecrypt: a note's description and
// body (and those of its history, which a fork's copy reads), and the sealed
// copy of a call's request digest. Everything else the module keeps is
// vocabulary and stays clear.
func (m *Module) RecryptTables() []domain.SealedTable {
	// A note's scope is its session's content scope, else its partition's,
	// else its app's (domain.ModuleSealer.RowScope).
	bySession := func(scope domain.ScopeKey) (string, []any) {
		cond, args := domain.SessionContentWhere(scope)
		return "session_id IN (SELECT id FROM session WHERE " + cond + ")", args
	}
	notes := func(scope domain.ScopeKey) (string, []any) {
		sess, args := bySession(scope)
		if scope.Kind() == domain.ScopePartition {
			return "(" + sess + " OR (session_id = '' AND app = ? AND partition_id = ?))", append(args, scope.App(), scope.Holder())
		}
		return "(" + sess + " OR (session_id = '' AND app = ? AND partition_id = ''))", append(args, scope.App())
	}
	text := func(class string) func(domain.RecryptRow, string) string {
		return func(_ domain.RecryptRow, path string) string {
			if path == "" {
				return class
			}
			return ""
		}
	}
	noteColumns := []domain.SealedColumn{
		{Name: "description", Class: text(recryptClassDescription)},
		{Name: "body", Class: text(recryptClassBody)},
	}
	return []domain.SealedTable{
		{
			Name:    "memory_note",
			Key:     []domain.SealedKey{{Name: "app"}, {Name: "partition_id"}, {Name: "session_id"}, {Name: "among"}, {Name: "owner"}, {Name: "note_key"}},
			Where:   notes,
			Columns: noteColumns,
		},
		{
			// only a session's notes keep history
			Name: "memory_note_revision",
			Key:  []domain.SealedKey{{Name: "app"}, {Name: "session_id"}, {Name: "among"}, {Name: "owner"}, {Name: "note_key"}, {Name: "seq", Int: true}},
			Where: func(scope domain.ScopeKey) (string, []any) {
				return bySession(scope)
			},
			Columns: noteColumns,
		},
		{
			// the call row names no partition: a call of a partition's or
			// the app's note is a row of the app with no session, and the
			// sealed text's own scope says which
			Name: "memory_call",
			Key:  []domain.SealedKey{{Name: "app"}, {Name: "session_id"}, {Name: "written_by"}, {Name: "call_id"}},
			Where: func(scope domain.ScopeKey) (string, []any) {
				sess, args := bySession(scope)
				return "(" + sess + " OR (session_id = '' AND app = ?))", append(args, scope.App())
			},
			Columns: []domain.SealedColumn{{Name: "digest", Class: text(recryptClassCallDigest)}},
		},
	}
}
