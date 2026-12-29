package sqlplane

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// KernelTables are the kernel's tables that hold sealed values or names of
// blobs (docs/2026-12-26-design-content-encryption.md Appendix A): the same
// logical schema on SQLite and PostgreSQL, so one description serves both.
// The ledger's blobs are walked beside them (KernelLedgerBlobs).
func KernelTables() []domain.SealedTable {
	byScope := func(scope domain.ScopeKey) (string, []any) { return "content_scope = ?", []any{string(scope)} }
	sessionHome := func(row domain.RecryptRow, _ domain.ScopeKey) []string {
		if s := row["session_id"]; s != "" {
			return []string{s}
		}
		return nil
	}
	return []domain.SealedTable{
		{
			Name: "session", Key: []domain.SealedKey{{Name: "id"}},
			Where: sessionWhere,
			Columns: []domain.SealedColumn{
				{Name: "params", Type: domain.ColumnJSONB, Class: wholeOrHead(classParams)},
				{Name: "participants", Type: domain.ColumnJSONB, Class: func(_ domain.RecryptRow, p string) string {
					if p == "[].name" {
						return className
					}
					return ""
				}},
				{Name: "outcome", Type: domain.ColumnJSONB, Class: func(_ domain.RecryptRow, p string) string {
					switch p {
					case "", "$enc":
						return classBody
					case "successor.params":
						return classSuccessor
					}
					return ""
				}},
				// a flagged external id and flagged labels, sealed beside the digest forms
				{Name: "external_sealed", Class: func(_ domain.RecryptRow, p string) string {
					if p == "" {
						return classPIIExternal
					}
					return ""
				}},
				{Name: "label_sealed", Type: domain.ColumnJSONB, Class: func(_ domain.RecryptRow, p string) string {
					if p != "" {
						return classPIILabel // a member named for its label
					}
					return ""
				}},
				// the archive record names the archive file, a blob of the session's home
				{Name: "archive", Type: domain.ColumnJSONB, Class: func(domain.RecryptRow, string) string { return "" },
					Homes: func(row domain.RecryptRow, _ domain.ScopeKey) []string { return []string{row["id"]} }},
			},
		},
		{
			Name: "agent", Key: []domain.SealedKey{{Name: "id"}}, Extra: []string{"session_id"},
			Where: byScope,
			Columns: []domain.SealedColumn{
				{Name: "state", Class: wholeOrHead(classState), Homes: sessionHome},
				{Name: "projection", Type: domain.ColumnJSONB, Class: projectionClass},
				{Name: "initial_projection", Type: domain.ColumnJSONB, Class: projectionClass},
				{Name: "instance_key_sealed", Class: func(_ domain.RecryptRow, p string) string {
					if p == "" {
						return classPIIInstance
					}
					return ""
				}},
			},
		},
		{
			// PostgreSQL's message keeps no content_scope column (SQLite's does):
			// the session row says which scope a message is under on both
			Name: "message", Key: []domain.SealedKey{{Name: "seq", Int: true}}, Extra: []string{"session_id"},
			Where: func(scope domain.ScopeKey) (string, []any) {
				cond, args := sessionWhere(scope)
				return "session_id IN (SELECT id FROM session WHERE " + cond + ")", args
			},
			Columns: []domain.SealedColumn{
				{Name: "payload", Type: domain.ColumnJSONB, Class: func(_ domain.RecryptRow, p string) string { return bodyClass(p) }, Homes: sessionHome},
			},
		},
		{
			Name: "turn_step", Key: []domain.SealedKey{{Name: "agent_id"}, {Name: "epoch", Int: true}, {Name: "step", Int: true}}, Extra: []string{"session_id"},
			Where: byScope,
			Columns: []domain.SealedColumn{
				{Name: "projection", Type: domain.ColumnJSONB, Class: projectionClass},
				{Name: "notes", Type: domain.ColumnJSONB, Class: func(_ domain.RecryptRow, p string) string {
					if p == "[].body" {
						return classNote
					}
					return ""
				}, Homes: sessionHome},
			},
		},
		{
			Name: "ledger_event", Key: []domain.SealedKey{{Name: "pos", Int: true}}, Extra: []string{"session_id"},
			Where: byScope,
			Columns: []domain.SealedColumn{
				{Name: "payload", Type: domain.ColumnJSONB, Class: func(_ domain.RecryptRow, p string) string { return bodyClass(p) }, Homes: sessionHome},
			},
		},
		{
			Name: "lifecycle_call", Key: []domain.SealedKey{{Name: "id", Int: true}}, Extra: []string{"session_id"},
			Where: byScope,
			Columns: []domain.SealedColumn{
				{Name: "successor", Type: domain.ColumnJSONB, Class: func(_ domain.RecryptRow, p string) string {
					if p == "params" {
						return classSuccessor
					}
					return ""
				}},
				{Name: "export", Type: domain.ColumnJSON, Class: wholeOrHead(classExport)},
			},
		},
	}
}

func projectionClass(_ domain.RecryptRow, p string) string {
	if p == "" || p == "$enc" {
		return classProjection
	}
	return ""
}

func sessionWhere(scope domain.ScopeKey) (string, []any) { return domain.SessionContentWhere(scope) }

// wholeOrHead is the class of a value stored sealed whole (a JSON string) or
// as a clear head beside its sealed whole ("$enc").
func wholeOrHead(class string) func(domain.RecryptRow, string) string {
	return func(_ domain.RecryptRow, p string) string {
		if p == "" || p == "$enc" {
			return class
		}
		return ""
	}
}

// KernelForms are the kernel's tables whose clear columns hold the digest
// forms of a flagged control field (content/kernel/pii.go): re-hashed from
// the sealed texts beside them when the digest key of the app's scope is
// replaced.
func KernelForms() []Unit {
	return []Unit{
		Forms(domain.FormTable{
			Name: "session", Key: []domain.SealedKey{{Name: "id"}},
			Extra:   []string{"external_sealed", "label_sealed"},
			Columns: []domain.SealedColumn{{Name: "external_id"}, {Name: "labels", Type: domain.ColumnJSONB}},
			Where: func(app string) (string, []any) {
				return "app = ? AND (external_sealed <> '' OR label_sealed <> '{}')", []any{app}
			},
			Rehash: func(_ context.Context, row domain.RecryptRow, open func(class, sealed string) (string, error), form func(string) (string, error)) (map[string]string, error) {
				out := map[string]string{}
				if sealed := row["external_sealed"]; sealed != "" {
					plain, err := open(classPIIExternal, sealed)
					if err != nil {
						return nil, err
					}
					f, err := form(plain)
					if err != nil {
						return nil, err
					}
					if f != row["external_id"] {
						out["external_id"] = f
					}
				}
				var sealed, labels map[string]string
				if err := json.Unmarshal([]byte(row["label_sealed"]), &sealed); err != nil || len(sealed) == 0 {
					return out, nil
				}
				if err := json.Unmarshal([]byte(row["labels"]), &labels); err != nil {
					return nil, err
				}
				changed := false
				for key, text := range sealed {
					plain, err := open(classPIILabel, text)
					if err != nil {
						return nil, err
					}
					f, err := form(plain)
					if err != nil {
						return nil, err
					}
					if labels[key] != f {
						labels[key], changed = f, true
					}
				}
				if changed {
					b, _ := json.Marshal(labels)
					out["labels"] = string(b)
				}
				return out, nil
			},
		}),
		Forms(domain.FormTable{
			Name: "agent", Key: []domain.SealedKey{{Name: "id"}},
			Extra:   []string{"instance_key_sealed", "definition_urn"},
			Columns: []domain.SealedColumn{{Name: "instance_key"}, {Name: "name"}},
			Where: func(app string) (string, []any) {
				return "instance_key_sealed <> '' AND session_id IN (SELECT id FROM session WHERE app = ?)", []any{app}
			},
			Rehash: func(_ context.Context, row domain.RecryptRow, open func(class, sealed string) (string, error), form func(string) (string, error)) (map[string]string, error) {
				plain, err := open(classPIIInstance, row["instance_key_sealed"])
				if err != nil {
					return nil, err
				}
				f, err := form(plain)
				if err != nil {
					return nil, err
				}
				_, template, _, err := domain.ParseDefinitionURN(row["definition_urn"])
				if err != nil {
					return nil, err
				}
				out := map[string]string{}
				if f != row["instance_key"] {
					out["instance_key"] = f
				}
				if name := domain.InstanceName(template, f); name != row["name"] {
					out["name"] = name
				}
				return out, nil
			},
		}),
	}
}
