package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The classes a kernel value is sealed under (docs/2026-12-26-design-content-
// encryption.md §5): the associated data of a seal is the scope, the key's
// version and the class, so a value copied into another class or another
// tenant's scope does not open. The binder, a fork and a bounce move a body
// between a blob, a message payload and an event payload in SQL, so those
// share one class; the rest are columns nothing copies.
const (
	classBody       = "kernel.body"       // an entry, a message, outbox or event payload, a step's entries
	classState      = "kernel.state"      // an actor's state
	classProjection = "kernel.projection" // an actor's projection
	classParams     = "kernel.params"     // a session's params
	classNote       = "kernel.note"       // a step note's body
	className       = "kernel.name"       // a participant's name
	classSuccessor  = "kernel.successor"  // an outcome's successor.params, copied whole into the owed call
	classExport     = "kernel.export"     // a module's per-session export
)

// encMember is the member that holds the sealed whole of a payload whose
// head stays clear beside it (§3.2).
const encMember = "$enc"

// heldCount is the member of a projection's head that counts what it holds
// (the session listing's "held" reads it): computed when the projection is
// sealed, never part of what a reader gets back.
const heldCount = "held_n"

// codec seals and opens kernel values with a content cipher.
type codec struct {
	c domain.ContentCipher
	// pii is the PII detector asked about the control fields (pii.go); nil
	// asks no one
	pii domain.PIIDetector
}

// scopeOf is the scope a row's content is sealed under, refusing a row
// that states none: a sealed node never seals under a scope it guessed.
func scopeOf(o domain.ContentOwner, what string) (domain.ScopeKey, error) {
	if o.IsZero() {
		return "", domain.New(domain.CodeContentScopeMismatch, "a write of "+what+" states no content scope: a sealed node refuses content it cannot place under a key").WithRetryable(false)
	}
	return o.Scope(), nil
}

// readScope is scopeOf for a row read: a stored row that names no scope
// cannot be opened.
func readScope(o domain.ContentOwner, what string) (domain.ScopeKey, error) {
	if o.IsZero() {
		return "", domain.New(domain.CodeContentScope, "a stored "+what+" names no content scope, so its content cannot be opened")
	}
	return o.Scope(), nil
}

// whole seals plain as one JSON string.
func (k codec) whole(ctx context.Context, scope domain.ScopeKey, class string, plain []byte) (json.RawMessage, error) {
	text, err := k.c.Seal(ctx, scope, class, plain)
	if err != nil {
		return nil, err
	}
	return marshalString(text), nil
}

func marshalString(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

// sealedString reads raw as a JSON string holding a sealed text.
func sealedString(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) < 2 || raw[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || !domain.IsSealed(s) {
		return "", false
	}
	return s, true
}

// openWhole opens a JSON string holding a sealed text; anything else is a
// plain value where only a sealed one is admitted.
func (k codec) openWhole(ctx context.Context, scope domain.ScopeKey, class string, raw json.RawMessage) (json.RawMessage, error) {
	s, ok := sealedString(raw)
	if !ok {
		return nil, domain.New(domain.CodeContentUnsealed, "a "+class+" value is stored in clear where only a sealed one is admitted")
	}
	b, err := k.c.Open(ctx, scope, class, s)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// ---- values with no head: state, entries, a note's body --------------------

// sealPlain seals raw whole (nil and empty stay as they are); digest is
// its keyed digest, for the values that name a blob.
func (k codec) sealPlain(ctx context.Context, scope domain.ScopeKey, class string, raw json.RawMessage, wantDigest bool) (json.RawMessage, string, error) {
	if len(raw) == 0 {
		return raw, "", nil
	}
	out, err := k.whole(ctx, scope, class, raw)
	if err != nil {
		return nil, "", err
	}
	if !wantDigest {
		return out, "", nil
	}
	d, err := k.c.Digest(ctx, scope, raw)
	if err != nil {
		return nil, "", err
	}
	return out, d, nil
}

func (k codec) openPlain(ctx context.Context, scope domain.ScopeKey, class string, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	return k.openWhole(ctx, scope, class, raw)
}

// ---- a head and a sealed whole ---------------------------------------------

// pathGet reads a dotted member of an object.
func pathGet(obj map[string]json.RawMessage, path string) (json.RawMessage, bool) {
	head, rest, nested := strings.Cut(path, ".")
	v, ok := obj[head]
	if !ok {
		return nil, false
	}
	if !nested {
		return v, true
	}
	var sub map[string]json.RawMessage
	if json.Unmarshal(v, &sub) != nil {
		return nil, false
	}
	return pathGet(sub, rest)
}

// pathSet writes a dotted member into dst, making the objects on the way.
func pathSet(dst map[string]any, path string, v json.RawMessage) {
	head, rest, nested := strings.Cut(path, ".")
	if !nested {
		dst[head] = v
		return
	}
	sub, _ := dst[head].(map[string]any)
	if sub == nil {
		sub = map[string]any{}
		dst[head] = sub
	}
	pathSet(sub, rest, v)
}

// sealHead stores raw as its clear head (the members of paths that it
// has), the in-place members sealed where they stand, and the whole of raw
// sealed beside them under encMember. A value that is not an object has no
// head: it is sealed whole as a string. extra are members added to the head
// (a projection's count).
func (k codec) sealHead(ctx context.Context, scope domain.ScopeKey, class string, raw json.RawMessage, head, inPlace []string, extra func(map[string]json.RawMessage) map[string]json.RawMessage) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' || json.Unmarshal(t, &obj) != nil {
		return k.whole(ctx, scope, class, raw)
	}
	out := map[string]any{}
	for _, p := range append(slices.Clone(head), inPlace...) {
		keepParents(out, obj, p)
	}
	for _, p := range head {
		if v, ok := pathGet(obj, p); ok {
			pathSet(out, p, v)
		}
	}
	for _, p := range inPlace {
		v, ok := pathGet(obj, p)
		if !ok {
			continue
		}
		sealed, err := k.whole(ctx, scope, classSuccessor, v)
		if err != nil {
			return nil, err
		}
		pathSet(out, p, sealed)
	}
	if extra != nil {
		for n, v := range extra(obj) {
			out[n] = v
		}
	}
	text, err := k.c.Seal(ctx, scope, class, raw)
	if err != nil {
		return nil, err
	}
	out[encMember] = text
	b, err := json.Marshal(out)
	if err != nil {
		return nil, domain.Internal("a sealed head was not encoded", err)
	}
	return b, nil
}

// openHead opens a value sealHead stored, returning the original bytes.
// overlay says the clear head wins over the sealed copy where they differ
// (a head a store rewrote, a fork's ids). A plain object (nothing sealed
// beside its head) is returned as it stands when plainOK says it may be.
func (k codec) openHead(ctx context.Context, scope domain.ScopeKey, class string, raw json.RawMessage, head []string, overlay, plainOK bool, admit ...string) (json.RawMessage, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "null" {
		// no body: a send with none is stored as null, and has nothing to seal
		return raw, nil
	}
	if t[0] == '"' {
		return k.openWhole(ctx, scope, class, t)
	}
	if t[0] != '{' {
		if plainOK {
			return raw, nil
		}
		return nil, domain.New(domain.CodeContentUnsealed, "a "+class+" value is stored in clear where only a sealed one is admitted")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(t, &obj); err != nil {
		return nil, domain.Internal("a stored "+class+" value is not an object", err)
	}
	enc, ok := obj[encMember]
	if !ok {
		// nothing sealed beside the head: a value the store itself wrote
		// whole in control members (a terminate's reason, a child's close)
		if plainOK || onlyHead(obj, append(append([]string{}, head...), admit...)) {
			return raw, nil
		}
		return nil, domain.New(domain.CodeContentUnsealed, "a "+class+" value is stored in clear where only a sealed one is admitted")
	}
	var text string
	if json.Unmarshal(enc, &text) != nil {
		return nil, domain.New(domain.CodeContentFormat, "a sealed head's "+encMember+" is not a sealed text")
	}
	whole, err := k.c.Open(ctx, scope, class, text)
	if err != nil {
		return nil, err
	}
	if !overlay {
		return whole, nil
	}
	return overlayHead(whole, obj, head)
}

// overlayHead puts the clear head's members over the opened whole where
// they differ.
func overlayHead(whole json.RawMessage, stored map[string]json.RawMessage, head []string) (json.RawMessage, error) {
	var orig map[string]json.RawMessage
	var changed map[string]any
	for _, p := range head {
		sv, ok := pathGet(stored, p)
		if !ok {
			continue
		}
		if orig == nil {
			if err := json.Unmarshal(whole, &orig); err != nil {
				return whole, nil
			}
		}
		ov, there := pathGet(orig, p)
		if there && sameJSON(ov, sv) {
			continue
		}
		if changed == nil {
			changed = map[string]any{}
		}
		pathSet(changed, p, sv)
	}
	if changed == nil {
		return whole, nil
	}
	merged := map[string]any{}
	for n, v := range orig {
		merged[n] = v
	}
	mergeInto(merged, changed)
	b, err := json.Marshal(merged)
	if err != nil {
		return nil, domain.Internal("a payload's head was not merged", err)
	}
	return b, nil
}

func mergeInto(dst, src map[string]any) {
	for n, v := range src {
		sm, isMap := v.(map[string]any)
		if !isMap {
			dst[n] = v
			continue
		}
		var dm map[string]any
		switch cur := dst[n].(type) {
		case map[string]any:
			dm = cur
		case json.RawMessage:
			var m map[string]json.RawMessage
			if json.Unmarshal(cur, &m) == nil {
				dm = map[string]any{}
				for kn, kv := range m {
					dm[kn] = kv
				}
			}
		}
		if dm == nil {
			dm = map[string]any{}
		}
		mergeInto(dm, sm)
		dst[n] = dm
	}
}

func sameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b)) {
		return true
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// ---- payloads ---------------------------------------------------------------

// sealPayload stores a payload of record and kind as its policy says
// (§3.2, Appendix A.2); digest is the keyed digest of the plaintext, for a
// payload that is stored as a blob.
func (k codec) sealPayload(ctx context.Context, scope domain.ScopeKey, rec domain.PayloadRecord, kind string, raw json.RawMessage) (json.RawMessage, string, error) {
	if len(raw) == 0 {
		return raw, "", nil
	}
	rule := domain.PayloadPolicy(rec, kind)
	if rule.Clear {
		return raw, "", nil
	}
	digest, err := k.c.Digest(ctx, scope, raw)
	if err != nil {
		return nil, "", err
	}
	if rule.Sealed() {
		out, err := k.whole(ctx, scope, classBody, raw)
		return out, digest, err
	}
	out, err := k.sealHead(ctx, scope, classBody, raw, rule.Head, rule.InPlace, nil)
	return out, digest, err
}

// openPayload is the inverse of sealPayload, and also opens a payload a
// store copied from another record (the binder copies an outbox payload
// into a message): the stored form says how it was sealed, the policy only
// which plain forms may stand.
func (k codec) openPayload(ctx context.Context, scope domain.ScopeKey, rec domain.PayloadRecord, kind string, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	rule := domain.PayloadPolicy(rec, kind)
	// what may stand unsealed is exactly what a store procedure writes in
	// clear: a control kind whole (the rule is Clear), and the head's own
	// members of the kinds the store makes (a terminate's reason, a child's
	// close). A value anyone with the database could write is not admitted
	// by a kind named in a clear column (§3.1).
	head, plainOK := rule.Head, rule.Clear
	if rec == domain.RecordMessage {
		// a message a binding delivered carries the payload of the outbox
		// row or the ledger event it matched, as that row stored it: its
		// form is that row's, and a kind clear there (a control event the
		// store writes) is clear here
		for _, src := range []domain.PayloadRecord{domain.RecordOutbox, domain.RecordEvent} {
			r := domain.PayloadPolicy(src, kind)
			head = append(append([]string{}, head...), r.Head...)
			plainOK = plainOK || r.Clear
		}
	}
	rule.Head = head
	var admit []string
	if isParticipantEvent(kind) {
		// the participant's name, sealed where the row held it and copied
		admit = []string{"name"}
	}
	out, err := k.openHead(ctx, scope, classBody, raw, rule.Head, rec != domain.RecordMessage, plainOK, admit...)
	if err != nil && domain.HasCode(err, domain.CodeContentUnsealed) {
		err = domain.New(domain.CodeContentUnsealed, fmt.Sprintf("a %s %s payload is stored in clear where only a sealed one is admitted", rec, kind))
	}
	if err == nil && isParticipantEvent(kind) {
		out, err = k.openEventName(ctx, scope, out)
	}
	return out, err
}

func isParticipantEvent(kind string) bool {
	return kind == domain.LedgerEventParticipantJoined || kind == domain.LedgerEventParticipantLeft || kind == domain.LedgerEventParticipantIdentified
}

// openEventName opens the participant's name a participant event carries
// as the participant row held it (sealed in place, copied by the store).
func (k codec) openEventName(ctx context.Context, scope domain.ScopeKey, raw json.RawMessage) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return raw, nil
	}
	name, ok := obj["name"]
	if !ok {
		return raw, nil
	}
	var text string
	if json.Unmarshal(name, &text) != nil || !domain.IsSealed(text) {
		return nil, domain.New(domain.CodeContentUnsealed, "a participant event carries a name stored in clear")
	}
	b, err := k.c.Open(ctx, scope, className, text)
	if err != nil {
		return nil, err
	}
	obj["name"] = marshalString(string(b))
	return json.Marshal(obj)
}

// ---- a projection ------------------------------------------------------------

func projectionHead() []string { return domain.FieldHead("Agent.Projection") }

// sealProjection stores a projection as its clear head (the status, the
// phase, the inbox and join facts, the count of what it holds) beside the
// whole sealed.
func (k codec) sealProjection(ctx context.Context, scope domain.ScopeKey, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	var head []string
	for _, h := range projectionHead() {
		if h != heldCount {
			head = append(head, h)
		}
	}
	return k.sealHead(ctx, scope, classProjection, raw, head, nil, func(obj map[string]json.RawMessage) map[string]json.RawMessage {
		held, ok := obj["held"]
		if !ok {
			return nil
		}
		var items []json.RawMessage
		if json.Unmarshal(held, &items) != nil {
			return nil
		}
		return map[string]json.RawMessage{heldCount: json.RawMessage(itoa(len(items)))}
	})
}

func (k codec) openProjection(ctx context.Context, scope domain.ScopeKey, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	return k.openHead(ctx, scope, classProjection, raw, nil, false, false)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// ---- notes ---------------------------------------------------------------------

func (k codec) sealNotes(ctx context.Context, scope domain.ScopeKey, notes []domain.Note) ([]domain.Note, error) {
	if len(notes) == 0 {
		return notes, nil
	}
	out := make([]domain.Note, len(notes))
	for i, n := range notes {
		out[i] = n
		if len(n.Body) == 0 || domain.NotePolicy(n.Type).Clear {
			continue
		}
		b, _, err := k.sealPlain(ctx, scope, classNote, n.Body, false)
		if err != nil {
			return nil, err
		}
		out[i].Body = b
	}
	return out, nil
}

func (k codec) openNotes(ctx context.Context, scope domain.ScopeKey, notes []domain.Note) ([]domain.Note, error) {
	if len(notes) == 0 {
		return notes, nil
	}
	out := make([]domain.Note, len(notes))
	for i, n := range notes {
		out[i] = n
		if len(n.Body) == 0 || domain.NotePolicy(n.Type).Clear {
			continue
		}
		b, err := k.openWhole(ctx, scope, classNote, n.Body)
		if err != nil {
			return nil, err
		}
		out[i].Body = b
	}
	return out, nil
}

// onlyHead reports whether obj holds no member outside head (a nested
// member of head, "a.b", admits its parent "a").
func onlyHead(obj map[string]json.RawMessage, head []string) bool {
	for n := range obj {
		found := false
		for _, h := range head {
			if h == n || strings.HasPrefix(h, n+".") {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// keepParents makes in dst the objects a dotted path passes through when
// obj has them as objects, even with nothing of the path under them: a
// successor of {} still asks for a successor.
func keepParents(dst map[string]any, obj map[string]json.RawMessage, path string) {
	head, rest, nested := strings.Cut(path, ".")
	if !nested {
		return
	}
	v, ok := obj[head]
	if !ok {
		return
	}
	var sub map[string]json.RawMessage
	if json.Unmarshal(v, &sub) != nil || sub == nil {
		return
	}
	d, _ := dst[head].(map[string]any)
	if d == nil {
		d = map[string]any{}
		dst[head] = d
	}
	keepParents(d, sub, rest)
}
