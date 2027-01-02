package boundaries_test

import (
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/schedules"
)

// The content classes of the modules' stores and of the two seams outside
// the kernel (docs/2026-12-26-design-content-encryption.md §9, A.5, A.6):
// whether user content (text, model output, tool results, notes, documents,
// error texts) crosses a method.
//
//   - in: a write carrying content
//   - out: a read returning content
//   - both: takes and returns content (or copies it inside the store)
//   - ctl: control data only: ids, statuses, positions, counters, leases,
//     timestamps, configuration
//
// A new method fails the test until it is classed here.
var moduleContentClasses = map[string]map[string]string{
	"memory": {
		"Get":             "out",
		"List":            "out",
		"Put":             "both",
		"Delete":          "both", // returns the deleted note and the call result
		"CopySession":     "both", // server-side copy of note bodies; counted as content so a sealed store can re-key
		"DeleteSession":   "ctl",
		"DeletePartition": "ctl",
		"SessionRows":     "ctl",
		"SessionsAfter":   "ctl",
	},
	"artifacts": {
		"Get":                "out",
		"List":               "out",
		"Versions":           "out",
		"Put":                "both",
		"Delete":             "both", // takes and returns a Version (patch)
		"CopySession":        "both", // server-side copy of version patches; counted as content so a sealed store can re-key
		"DeleteScope":        "ctl",
		"DeleteSession":      "ctl",
		"SessionRows":        "ctl",
		"SessionScopesAfter": "ctl",
	},
	"outbound": {
		"Open":          "in", // the cursor's target moves to the secret plane (A.5)
		"Fail":          "in", // Attempt.error is content (A.5)
		"Attempts":      "out",
		"Cursors":       "out",
		"DeadLetters":   "out",
		"Advance":       "ctl",
		"Claim":         "ctl",
		"Close":         "ctl",
		"DeleteSession": "ctl",
		"Finish":        "ctl",
		"Remove":        "ctl",
		"SessionsAfter": "ctl",
	},
	"coding": {
		"AddWait":          "in", // coding_wait.pattern is content
		"EndCall":          "in", // the outcome is error text (coding_call.outcome)
		"OweDestroy":       "in", // cause is error text
		"DestroyAttempted": "in", // cause is error text
		"Get":              "out",
		"List":             "out",
		"Held":             "out",
		"Closed":           "out",
		"Hosts":            "out",
		"Delete":           "out", // returns the Workspace row (error text columns)
		"DeleteSession":    "out", // returns the Workspace rows (error text columns)
		"ListWaits":        "out",
		"DueWaits":         "out",
		"OwedDestroys":     "out",
		"DueDestroys":      "out",
		"Create":           "both", // Workspace rows carry host_reason and host_save_cause (error text)
		"Materialize":      "both", // Workspace rows carry host_reason and host_save_cause
		"SetHost":          "both", // HostPlacement carries host_reason and host_save_cause
		"RecordCall":       "both", // CallRecord.Outcome is error text
		"Approval":         "ctl",  // the key is a keyed digest; the command's text is never stored
		"Attend":           "ctl",
		"Close":            "ctl",
		"DeleteActor":      "ctl",
		"DestroyDone":      "ctl",
		"Environment":      "ctl",
		"ForgetCalls":      "ctl",
		"Prune":            "ctl",
		"Release":          "ctl",
		"RememberApproval": "ctl",
		"RemoveWaits":      "ctl",
		"SessionRows":      "ctl",
		"SessionsAfter":    "ctl",
		"SetHead":          "ctl",
		"SetLeftOut":       "ctl",
	},
	"schedules": {
		"Record":        "in",
		"Arm":           "out", // returns the Run, whose last_error is content
		"Firings":       "out",
		"Runs":          "out",
		"Advance":       "ctl",
		"Claim":         "ctl",
		"ClearSession":  "ctl",
		"Pause":         "ctl", // takes a reason string only; the row's last_error is not touched
		"Resume":        "ctl",
		"SessionRows":   "ctl",
		"SessionsAfter": "ctl",
	},
	"quality": {
		"CreateCase":             "in",
		"CreateRun":              "in",
		"PutReplay":              "in",
		"PutGrade":               "in",
		"AddMatch":               "in",
		"UpdateMatch":            "in", // a match's error and reason are content
		"GetCase":                "out",
		"CaseAt":                 "out",
		"ListCases":              "out",
		"ListCasesOfOrigin":      "out",
		"ListCasesOfSession":     "out",
		"GetRun":                 "out",
		"ListRuns":               "out",
		"ListProbeRunsOfOrigin":  "out",
		"ListProbeRunsOfSession": "out",
		"GetReplay":              "out",
		"ListReplays":            "out",
		"ListGrades":             "out",
		"ListGradesOfPartition":  "out",
		"ClaimDue":               "out", // returns matches, whose error and reason are content
		"ListMatches":            "out",
		"SetCaseMarks":           "both",
		"UpdateRun":              "both",
		"AddCounts":              "ctl",
		"CasesWithPrefix":        "ctl", // returns prefix names only, not the blobs
		"ClaimFollows":           "ctl",
		"CloseFollow":            "ctl",
		"CreateExperiment":       "ctl", // experiments are control (A.5)
		"DeleteBenchmark":        "ctl",
		"DeleteCase":             "ctl",
		"DeleteEval":             "ctl",
		"DeleteExperiment":       "ctl",
		"DeleteFollow":           "ctl",
		"DeleteMonitor":          "ctl",
		"DeletePartitionRows":    "ctl",
		"DeleteReplays":          "ctl",
		"DeleteRun":              "ctl",
		"DeleteSessionRows":      "ctl",
		"FollowSessionsAfter":    "ctl",
		"GetBenchmark":           "ctl",
		"GetEval":                "ctl", // operator-authored matchers and judges are control (A.5)
		"GetExperiment":          "ctl",
		"GetFollow":              "ctl",
		"GetMonitor":             "ctl",
		"HasLiveGrade":           "ctl",
		"ListBenchmarks":         "ctl",
		"ListCounts":             "ctl",
		"ListEvals":              "ctl",
		"ListExperiments":        "ctl",
		"ListMonitors":           "ctl",
		"OpenFollow":             "ctl",
		"PutBenchmark":           "ctl",
		"PutEval":                "ctl",
		"PutMonitor":             "ctl",
		"SaveFollow":             "ctl",
		"UpdateExperiment":       "ctl",
	},
	"connections": {
		"ClaimRefresh":  "ctl",
		"DeleteHolder":  "ctl",
		"DeleteSession": "ctl",
		"DeleteStatus":  "ctl",
		"FinishRefresh": "ctl", // tokens are in the secret plane; the status row holds none
		"GetStatus":     "ctl",
		"ListStatus":    "ctl",
		"PutState":      "ctl", // the verifier is already sealed by the node's cipher (A.5)
		"PutStatus":     "ctl",
		"PutWait":       "ctl",
		"SessionRows":   "ctl",
		"SessionsAfter": "ctl",
		"SweepStates":   "ctl",
		"SweepWaits":    "ctl",
		"TakeState":     "ctl",
		"TakeWaits":     "ctl",
	},
	"ephemeral": {
		"AppendStream": "in",
		"Set":          "in",
		"HashSet":      "in",
		"Get":          "out",
		"HashGet":      "out",
		"HashGetAll":   "out",
		"ReadStreams":  "out",
		"Del":          "ctl",
		"HashDel":      "ctl",
		"StreamExpiry": "ctl",
		"StreamInfo":   "ctl", // lengths and ids only
	},
	"artifactstore": {
		"Put":            "in",
		"PutNamed":       "in",
		"SetDescription": "in",
		"Offer":          "ctl", // a flag on the record: no content
		"Get":            "out",
		"GetRange":       "out",
		"List":           "out",  // the listing carries the description, which is content (A.6)
		"Stat":           "out",  // carries the description, which is content (A.6)
		"Copy":           "both", // server-side copy of a blob; counted as content so a sealed store can re-key
		"Delete":         "ctl",
		"DeleteSession":  "ctl",
	},
}

func TestEveryModuleStoreMethodIsClassedForContent(t *testing.T) {
	stores := map[string]reflect.Type{
		"memory":        reflect.TypeOf((*memory.Store)(nil)).Elem(),
		"artifacts":     reflect.TypeOf((*artifacts.Store)(nil)).Elem(),
		"outbound":      reflect.TypeOf((*outbound.Store)(nil)).Elem(),
		"coding":        reflect.TypeOf((*coding.Store)(nil)).Elem(),
		"schedules":     reflect.TypeOf((*schedules.Store)(nil)).Elem(),
		"quality":       reflect.TypeOf((*quality.Store)(nil)).Elem(),
		"connections":   reflect.TypeOf((*connections.Store)(nil)).Elem(),
		"ephemeral":     reflect.TypeOf((*domain.EphemeralStore)(nil)).Elem(),
		"artifactstore": reflect.TypeOf((*domain.ArtifactStore)(nil)).Elem(),
	}
	// the imports keep the interface types named in one place
	_ = []any{(*domain.EphemeralStore)(nil), (*artifacts.Store)(nil), (*coding.Store)(nil), (*connections.Store)(nil),
		(*memory.Store)(nil), (*outbound.Store)(nil), (*quality.Store)(nil), (*schedules.Store)(nil)}
	valid := map[string]bool{"in": true, "out": true, "both": true, "ctl": true}

	var names []string
	for n := range stores {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, store := range names {
		typ := stores[store]
		classes, ok := moduleContentClasses[store]
		if !ok {
			t.Errorf("store %s has no entry in moduleContentClasses", store)
			continue
		}
		have := map[string]bool{}
		for i := 0; i < typ.NumMethod(); i++ {
			name := typ.Method(i).Name
			have[name] = true
			class, ok := classes[name]
			if !ok {
				t.Errorf("%s.%s has no content class: add it to moduleContentClasses (in, out, both or ctl)", store, name)
				continue
			}
			if !valid[class] {
				t.Errorf("%s.%s has class %q, want one of in, out, both, ctl", store, name, class)
			}
		}
		for name := range classes {
			if !have[name] {
				t.Errorf("moduleContentClasses names %s.%s, which is no method of %s: remove it", store, name, typ)
			}
		}
	}
	for store := range moduleContentClasses {
		if _, ok := stores[store]; !ok {
			t.Errorf("moduleContentClasses has %s, which names no store", fmt.Sprint(store))
		}
	}
}
