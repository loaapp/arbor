package boundaries_test

import (
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// The honesty tests of content encryption
// (docs/2026-12-26-design-content-encryption.md §9, wave C2): every store
// method is classed by whether content crosses it, and every field of a row
// that crosses a seam is classed content or control, so a new method or a
// new column fails here until someone decides. The modules' stores and the
// ephemeral and artifact stores are classed in content_modules_test.go.
//
// in: content crosses into the store; out: it comes back out; both; ctl:
// control only (ids, positions, statuses, leases, counters, times).

// kernelContentClasses classes domain.CoordinationStore's 45 methods
// (Appendix C of the brief).
var kernelContentClasses = map[string]string{
	// Sessions
	"CreateSession": "both",                       // params, participants' names, the roots' state and projection, the boots
	"GetSession":    "out", "ForkSession": "both", // the rewrite of ids in what a fork copies (C4)
	"ImportSession": "in", "FindSessions": "out", "TallySessions": "ctl", "ListPartitions": "ctl",
	"SetCaps": "ctl", "TerminateSession": "ctl", "ArchiveSession": "ctl", "DeleteSession": "ctl",
	"OwedLifecycleCalls": "out", // the successor's params and the module's export
	"DeferLifecycleCall": "ctl", "AckLifecycleCall": "ctl", "AdvanceClock": "ctl", "MarkPartitionErasing": "ctl",
	// Actors
	"ListAgents": "out", "GetAgent": "out", "EnsureRootInstance": "in",
	"TerminateSubtree": "ctl", "KillSubtree": "ctl", "Sweep": "ctl",
	// Participants
	"JoinParticipant":  "in", // the name
	"LeaveParticipant": "ctl", "IdentifyParticipant": "ctl",
	// Inbox
	"InsertMessage": "in", "PeekDue": "out", "MessageByID": "out",
	// Bindings
	"ListBindings": "ctl", "StreamBacklog": "out", "MarkDelivered": "ctl", "OutsideSince": "out",
	// Claims
	"ClaimAgent": "out", "ClaimDue": "out", "RenewLeases": "ctl", "ReleaseLease": "ctl", "WatchWork": "ctl", "WatchEvict": "ctl",
	// Steps
	"CommitStep": "in", "AppendEvents": "in", "LoadSteps": "out",
	// Ledger
	"LedgerSince": "out", "LedgerEvents": "out", "SessionSnapshot": "out", "ActorLedger": "out",
}

// The catalog is the author's code and configuration, not tenant content
// (§1, A.4): every method is control. The directory's name and attributes
// are personal data, sealed under the environment's scope (directory/sealed, C9).
var catalogContentClass = "ctl"

var directoryContentClasses = map[string]string{
	"PutIdentity": "in", "ListIdentities": "out", "GetIdentity": "out", "RedeemInvite": "both", // the name an invite is redeemed with
	"RevokeIdentity": "out", "PutInvite": "in",
}

func TestEveryStoreMethodIsClassedForContent(t *testing.T) {
	valid := map[string]bool{"in": true, "out": true, "both": true, "ctl": true}
	check := func(name string, typ reflect.Type, class func(method string) (string, bool), names []string) {
		have := map[string]bool{}
		for i := 0; i < typ.NumMethod(); i++ {
			m := typ.Method(i).Name
			have[m] = true
			c, ok := class(m)
			if !ok {
				t.Errorf("%s.%s has no content class: add it to the table (in, out, both or ctl)", name, m)
			} else if !valid[c] {
				t.Errorf("%s.%s has class %q, want one of in, out, both, ctl", name, m, c)
			}
		}
		for _, n := range names {
			if !have[n] {
				t.Errorf("the table names %s.%s, which is no method of %s: remove it", name, n, typ)
			}
		}
	}
	keys := func(m map[string]string) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	in := func(m map[string]string) func(string) (string, bool) {
		return func(n string) (string, bool) { c, ok := m[n]; return c, ok }
	}
	check("domain.CoordinationStore", reflect.TypeOf((*domain.CoordinationStore)(nil)).Elem(), in(kernelContentClasses), keys(kernelContentClasses))
	check("directory.Store", reflect.TypeOf((*directory.Store)(nil)).Elem(), in(directoryContentClasses), keys(directoryContentClasses))
	check("catalog.Store", reflect.TypeOf((*catalog.Store)(nil)).Elem(), func(string) (string, bool) { return catalogContentClass, true }, nil)
}

// rowStructs are the structs of the kernel's stored rows that cross a seam
// (Appendix A.1), by the name their head policies use. A struct embedded in
// one is walked into.
var rowStructs = []any{
	domain.Session{}, domain.Definition{}, domain.Agent{}, domain.Message{}, domain.TurnStep{}, domain.LedgerEvent{},
	domain.OutboxEvent{}, domain.Participant{}, domain.LifecycleCall{}, domain.Binding{}, domain.Outcome{},
	domain.SuccessorSpec{}, domain.Note{},
}

func TestEveryRowFieldIsClassed(t *testing.T) {
	valid := []string{"seal", "head", "clear", "detect"}
	for _, row := range rowStructs {
		typ := reflect.TypeOf(row)
		var walk func(owner string, typ reflect.Type)
		walk = func(owner string, typ reflect.Type) {
			for i := 0; i < typ.NumField(); i++ {
				f := typ.Field(i)
				if f.Anonymous && f.Type.Kind() == reflect.Struct {
					walk(f.Type.Name(), f.Type)
					continue
				}
				if !f.IsExported() {
					continue
				}
				class, ok := f.Tag.Lookup("content")
				name := owner + "." + f.Name
				switch {
				case !ok:
					t.Errorf("%s has no content tag: classify it seal, head, clear or detect (docs/2026-12-26-design-content-encryption.md Appendix A)", name)
				case !slices.Contains(valid, class):
					t.Errorf("%s has content class %q, want one of %s", name, class, strings.Join(valid, ", "))
				case class == "head" && !domain.HasHeadPolicy(name):
					t.Errorf("%s is a head field and has no head policy: name its clear members in domain.FieldHead or its kind's rule in domain.PayloadPolicy or domain.NotePolicy", name)
				case class != "head" && domain.FieldHead(name) != nil:
					t.Errorf("%s has a head policy but is tagged %s", name, class)
				}
			}
		}
		walk(typ.Name(), typ)
	}
}
