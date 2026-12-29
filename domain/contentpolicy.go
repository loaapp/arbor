package domain

import "strings"

// What is sealed and what stays clear in a stored value
// (docs/2026-12-26-design-content-encryption.md §3.2, Appendix A.2 and A.3).
// A struct field of a stored row carries `content:"seal|head|clear|detect"`:
//
//   - seal: content, sealed whole;
//   - head: a value of which the members this file names stay clear, "a
//     clear head", and the rest is sealed (a payload by its record and kind:
//     PayloadPolicy; a step's note by its type: NotePolicy; a field of the
//     rows' own, by FieldHead);
//   - clear: control, stored as it is;
//   - detect: control by rule, clear unless the PII detector flags the value
//     (C11), then sealed and looked up by its keyed digest.
//
// The members a head keeps clear are the ones a procedure or a store reads
// inside a payload (Appendix B), so what they hold is control vocabulary by
// construction: a message kind, a role, a status, an id. A test pins each.

// The records whose payloads carry a head.
type PayloadRecord string

const (
	RecordMessage PayloadRecord = "message"
	RecordOutbox  PayloadRecord = "outbox"
	RecordEvent   PayloadRecord = "event"
)

// PayloadRule says how one payload is stored.
type PayloadRule struct {
	// Clear is a payload that is wholly control: stored as it is.
	Clear bool
	// Head are the members that stay clear (dotted for a nested one), the
	// rest sealed. Empty with Clear false: the payload is sealed whole, as
	// one JSON string, and not parsed at all.
	Head []string
	// InPlace are members (dotted for a nested one) a procedure copies
	// whole into another row without reading them (an outcome's
	// successor.params into the owed successor call): each is sealed where
	// it stands, on top of the whole payload being sealed beside the head,
	// so the copy carries it sealed.
	InPlace []string
}

// Sealed reports whether the rule seals the whole payload unparsed.
func (r PayloadRule) Sealed() bool { return !r.Clear && len(r.Head) == 0 && len(r.InPlace) == 0 }

var (
	ruleSealed = PayloadRule{}
	ruleClear  = PayloadRule{Clear: true}
	// agent_id where present: the rest of an event about an actor is text
	ruleAgent = PayloadRule{Head: []string{"agent_id"}}
	ruleFact  = PayloadRule{Head: []string{"type", "participant", "role", "subject", "audience"}}
	// a child's transition to its parent (ChildEvent): who, what, how it
	// ended and what it cost are control; the error text is not
	ruleChildEvent = PayloadRule{Head: []string{"child", "template", "event", "status", "exit_reason", "spent_micros", "hold"}}
)

// controlEventKinds are the platform events whose payload is all control
// (Appendix A.2): ids, positions, counts and times.
var controlEventKinds = map[string]bool{
	LedgerEventSpawn: true, LedgerEventInstanceOpened: true, LedgerEventForked: true, LedgerEventFork: true,
	LedgerEventImported: true, LedgerEventPark: true, LedgerEventUnpark: true, "cap_reached": true,
	LedgerEventClockAdvanced: true, LedgerEventScheduleFired: true, LedgerEventToolsChanged: true,
	LedgerEventSkillLoaded: true, LedgerEventSkillUnloaded: true, LedgerEventStatus: true,
}

// agentEventKinds are the events about an actor whose text is sealed and
// whose agent_id stays clear, where present (Appendix A.2); a kind ending in
// "." or "_" is a family.
var agentEventKinds = map[string]bool{
	LedgerEventModelFailure: true, LedgerEventIntercepted: true, LedgerEventInbox: true, LedgerEventRefusedAtDoor: true,
	LedgerEventReplyInvalid: true, LedgerEventMemoryExtracted: true, LedgerEventFoldFailed: true, LedgerEventTurnCrashed: true,
}

var agentEventFamilies = []string{"guardrail_", "approval_", "call_", "supervisor."}

// PayloadPolicy is how a payload of record and kind is stored. The common
// payloads (a user's text, a tool's result, a send's body) are sealed whole
// and never parsed; what no row names is sealed whole, so a new kind is
// protected until someone decides it is control.
func PayloadPolicy(record PayloadRecord, kind string) PayloadRule {
	switch record {
	case RecordMessage:
		if MessageKind(kind) == KindTerminate {
			// the end reason, read when the session closes (a bounded code, never prose)
			return PayloadRule{Head: []string{"reason"}}
		}
		return ruleSealed
	case RecordOutbox, RecordEvent:
		switch kind {
		case TypeHeard:
			return PayloadRule{Head: []string{"type"}}
		case KindOutcome:
			return PayloadRule{Head: []string{"status", "end_reason", "successor.labels"}, InPlace: []string{"successor.params"}}
		case LedgerEventParticipantJoined, LedgerEventParticipantLeft, LedgerEventParticipantIdentified:
			return ruleFact
		case string(KindChildEvent):
			// the kernel writes a child's close itself, in clear (ids, a
			// status, an exit code); a child's own event may add an error
			// text, which is sealed
			return ruleChildEvent
		}
		if record == RecordEvent {
			if controlEventKinds[kind] {
				return ruleClear
			}
			if agentEventKinds[kind] {
				return ruleAgent
			}
			for _, f := range agentEventFamilies {
				if strings.HasPrefix(kind, f) {
					return ruleAgent
				}
			}
		}
	}
	return ruleSealed
}

// NoteRule says how one step note's body is stored.
type NoteRule struct {
	Clear bool
	Head  []string
}

// controlNotes are the notes of ids, counts and hashes (Appendix A.3).
var controlNotes = map[string]bool{
	NoteState: true, NoteLabels: true, NoteBound: true, NoteClosed: true, NoteActivity: true,
	NoteNoProgress: true, NoteRetry: true,
}

// textNotes are the arbor.* notes that carry prose.
var textNotes = map[string]bool{NoteSummary: true}

// loopControlNotes are the loop's notes of counts and ids (Appendix A.3);
// every other loop.* note, and every type no row names, is sealed whole.
var loopControlNotes = []string{"loop.context_compacted", "loop.mark", "loop.pause_", "loop.max_", "loop.empty_completion"}

// NotePolicy is how the body of a step note of that type is stored.
func NotePolicy(typ string) NoteRule {
	if controlNotes[typ] {
		return NoteRule{Clear: true}
	}
	for _, p := range loopControlNotes {
		if typ == p || (strings.HasSuffix(p, "_") && strings.HasPrefix(typ, p)) {
			return NoteRule{Clear: true}
		}
	}
	return NoteRule{}
}

// fieldHeads are the clear members of the head fields of the rows' own, by
// "Struct.Field" (Appendix A.1). A payload's and a note's head is the
// record's or the type's (PayloadPolicy, NotePolicy), not listed here.
var fieldHeads = map[string][]string{
	// read at session start (params.uses); the app's inputs are sealed
	"Definition.Params": {"uses"},
	// who is present is queried with @> and ->>; the name is personal data
	"Session.Participants": {"id", "role", "subject", "audience", "scopes", "joined_at", "left_at"},
	// how a session ended feeds its listing and the close
	"Session.Outcome": {"status", "end_reason", "successor.labels"},
	// the projection splits into a control part the listing counts and a
	// content part (summary, shown, held[]): held_n is the count
	"Agent.Projection":        {"status", "phase", "held_n", "inbox", "join"},
	"Agent.InitialProjection": {"status", "phase", "held_n", "inbox", "join"},
	"TurnStep.Projection":     {"status", "phase", "held_n", "inbox", "join"},
	"LifecycleCall.Successor": {"labels"},
	"Outcome.Successor":       {"labels"},
}

// FieldHead is the members a head field keeps clear ("Struct.Field"), nil
// for a field whose head is a payload's or a note's by its kind (or none).
func FieldHead(field string) []string { return fieldHeads[field] }

// payloadFields are the head fields whose head is by record and kind or by
// note type, not a fixed list.
var payloadFields = map[string]bool{
	"Message.Payload": true, "OutboxEvent.Payload": true, "LedgerEvent.Payload": true,
	"TurnStep.Notes": true, "Note.Body": true,
}

// HasHeadPolicy reports whether a head field named "Struct.Field" has its
// head decided: a fixed list (FieldHead) or a policy by kind or type.
func HasHeadPolicy(field string) bool {
	_, ok := fieldHeads[field]
	return ok || payloadFields[field]
}
