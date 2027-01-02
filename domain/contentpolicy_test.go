package domain_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func isClear(r domain.PayloadRule, member string) bool {
	return r.Clear || slices.Contains(r.Head, member)
}

// Appendix B of the brief: what a procedure or a store reads inside a
// content column. Each member is clear in its payload's policy, or the
// store that reads it cannot read a sealed one.
func TestThePolicyKeepsClearEveryMemberAProcedureReads(t *testing.T) {
	reads := []struct {
		where  string
		record domain.PayloadRecord
		kind   string
		member string
	}{
		{"_maybe_close_session: a terminate's reason", domain.RecordMessage, string(domain.KindTerminate), "reason"},
		{"_binding_types: a heard entry's type (outbox)", domain.RecordOutbox, domain.TypeHeard, "type"},
		{"_binding_types: a heard entry's type (event)", domain.RecordEvent, domain.TypeHeard, "type"},
		{"_binding_roles: a fact's role", domain.RecordEvent, domain.LedgerEventParticipantJoined, "role"},
		{"_binding_roles: a fact's role (left)", domain.RecordEvent, domain.LedgerEventParticipantLeft, "role"},
		{"_binding_roles: a fact's role (identified)", domain.RecordEvent, domain.LedgerEventParticipantIdentified, "role"},
		{"_keep_outcome: an outcome's status", domain.RecordOutbox, domain.KindOutcome, "status"},
		{"_keep_outcome: an outcome's end reason", domain.RecordOutbox, domain.KindOutcome, "end_reason"},
		{"_session_successor_call: the successor's labels", domain.RecordOutbox, domain.KindOutcome, "successor.labels"},
		{"fork_session: a spawn's child and agent", domain.RecordEvent, domain.LedgerEventSpawn, "child"},
		{"fork_session: a spawn's agent", domain.RecordEvent, domain.LedgerEventSpawn, "agent_id"},
		{"fork_session: a park's retry_at", domain.RecordEvent, domain.LedgerEventPark, "retry_at"},
		{"fork_session: an instance's agent", domain.RecordEvent, domain.LedgerEventInstanceOpened, "agent_id"},
		{"fork_session: a model failure's agent", domain.RecordEvent, domain.LedgerEventModelFailure, "agent_id"},
	}
	for _, r := range reads {
		rule := domain.PayloadPolicy(r.record, r.kind)
		assert.True(t, isClear(rule, r.member), "%s: %q must stay clear in a %s %q payload, the policy gives %+v", r.where, r.member, r.record, r.kind, rule)
	}
	assert.Contains(t, domain.FieldHead("Definition.Params"), "uses", "create_session reads params.uses")
	for _, f := range []string{"Agent.Projection", "Agent.InitialProjection", "TurnStep.Projection"} {
		assert.Contains(t, domain.FieldHead(f), "held_n", "%s: the session listing counts held calls from held_n", f)
	}
	assert.Subset(t, domain.FieldHead("Session.Participants"), []string{"subject", "role", "left_at"}, "the listing's participant filters")
	assert.Subset(t, domain.FieldHead("Session.Outcome"), []string{"status", "end_reason"}, "the listing's outcome filter")
}

// What nothing names is sealed whole: a new kind is protected until
// someone decides it is control.
func TestAPayloadNoRowNamesIsSealedWhole(t *testing.T) {
	for _, rec := range []domain.PayloadRecord{domain.RecordMessage, domain.RecordOutbox, domain.RecordEvent} {
		for _, kind := range []string{"user_msg", "reply", "tool_result", "x.custom", ""} {
			assert.True(t, domain.PayloadPolicy(rec, kind).Sealed(), "%s %q", rec, kind)
		}
	}
}

func TestAPolicyNeverIsBothClearAndHeaded(t *testing.T) {
	for _, rec := range []domain.PayloadRecord{domain.RecordMessage, domain.RecordOutbox, domain.RecordEvent} {
		for _, kind := range allEventKinds(t) {
			r := domain.PayloadPolicy(rec, kind)
			assert.False(t, r.Clear && len(r.Head) > 0, "%s %q", rec, kind)
		}
	}
}

// sealedEventKinds are the platform events whose payload is sealed whole on
// purpose (text, or content-shaped), so that a new event kind has to be
// decided one way or the other: here, or in PayloadPolicy's tables.
var sealedEventKinds = []string{
	"budget_denied", "budget_lever", "context_compacted", "cost_call", "fork_replayed", "replay_branched",
	"max_steps", "redirect", "interrupt", "module_failed", "attachments.converted",
}

func TestEveryPlatformEventKindIsDecided(t *testing.T) {
	for _, kind := range allEventKinds(t) {
		sealed := domain.PayloadPolicy(domain.RecordEvent, kind).Sealed()
		listed := slices.Contains(sealedEventKinds, kind)
		if sealed {
			assert.True(t, listed, "event kind %q is sealed whole by default: decide it, in PayloadPolicy (control) or in sealedEventKinds (on purpose)", kind)
		} else {
			assert.False(t, listed, "event kind %q has a policy and is also listed as sealed whole", kind)
		}
	}
}

func TestEveryNoteTypeOfTheDomainHasARow(t *testing.T) {
	for _, typ := range constStrings(t, "Note", "arbor.") {
		known := domain.NotePolicy(typ).Clear || typ == domain.NoteSummary
		assert.True(t, known, "note type %q has no row in NotePolicy: decide whether its body is control (clear) or prose (sealed, listed with the summary)", typ)
	}
	assert.False(t, domain.NotePolicy(domain.NoteSummary).Clear, "a step's summary is prose")
	assert.True(t, domain.NotePolicy("loop.pause_for_input").Clear)
	assert.False(t, domain.NotePolicy("loop.note").Clear, "an unnamed loop note is sealed")
	assert.False(t, domain.NotePolicy("something.else").Clear)
}

func allEventKinds(t *testing.T) []string { return constStrings(t, "LedgerEvent", "") }

// constStrings is the string constants of the domain package whose name
// starts with prefix and whose value starts with valuePrefix.
func constStrings(t *testing.T, prefix, valuePrefix string) []string {
	t.Helper()
	pkgs, err := parser.ParseDir(token.NewFileSet(), ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	require.NoError(t, err)
	var out []string
	for _, pkg := range pkgs {
		for _, f := range pkg.Files {
			for _, d := range f.Decls {
				g, ok := d.(*ast.GenDecl)
				if !ok || g.Tok != token.CONST {
					continue
				}
				for _, s := range g.Specs {
					vs := s.(*ast.ValueSpec)
					for i, n := range vs.Names {
						if !strings.HasPrefix(n.Name, prefix) || i >= len(vs.Values) {
							continue
						}
						lit, ok := vs.Values[i].(*ast.BasicLit)
						if !ok || lit.Kind != token.STRING {
							continue
						}
						v, _ := strconv.Unquote(lit.Value)
						if strings.HasPrefix(v, valuePrefix) && v != "" {
							out = append(out, v)
						}
					}
				}
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
