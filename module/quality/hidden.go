package quality

import (
	"encoding/json"
	"sort"
)

// What a row of the module carries beside its fields on a node that seals
// its content (docs/2026-12-26-design-content-encryption.md, wave C7): the
// sealed whole of the row, "$enc", which module/quality/sealed puts beside
// the row's clear head, and a replay's app and partition, the scope it is
// sealed under. They are kept out of the type's fields, so the shape the
// API and the console read is the row's own, and ride in the JSON the
// stores keep (a store writes a row through encoding/json), by the row's
// own marshalling.

func marshalWith(plain any, extra map[string]string) ([]byte, error) {
	b, err := json.Marshal(plain)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(extra))
	for k, v := range extra {
		if v != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return b, nil
	}
	sort.Strings(keys)
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil, err
	}
	for _, k := range keys {
		if obj[k], err = json.Marshal(extra[k]); err != nil {
			return nil, err
		}
	}
	return json.Marshal(obj)
}

func hiddenOf(b []byte, names ...string) (map[string]string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, n := range names {
		if raw, ok := obj[n]; ok {
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				return nil, err
			}
			out[n] = s
		}
	}
	return out, nil
}

const encMember = "$enc"

// Enc is the sealed whole of the row, "" for a row that is not sealed;
// WithEnc is the row carrying it. Only module/quality/sealed sets it.
func (c Case) Enc() string               { return c.enc }
func (c Case) WithEnc(s string) Case     { c.enc = s; return c }
func (r Run) Enc() string                { return r.enc }
func (r Run) WithEnc(s string) Run       { r.enc = s; return r }
func (g Grade) Enc() string              { return g.enc }
func (g Grade) WithEnc(s string) Grade   { g.enc = s; return g }
func (m Match) Enc() string              { return m.enc }
func (m Match) WithEnc(s string) Match   { m.enc = s; return m }
func (r Replay) Enc() string             { return r.enc }
func (r Replay) WithEnc(s string) Replay { r.enc = s; return r }

// Placed is the app and the origin partition of the case a replay is of.
func (r Replay) Placed() (app, partition string) { return r.app, r.partition }

// PlacedIn is the replay of a case of app, in partition.
func (r Replay) PlacedIn(app, partition string) Replay { r.app, r.partition = app, partition; return r }

func (c Case) MarshalJSON() ([]byte, error) {
	type plain Case
	return marshalWith(plain(c), map[string]string{encMember: c.enc})
}

func (c *Case) UnmarshalJSON(b []byte) error {
	type plain Case
	if err := json.Unmarshal(b, (*plain)(c)); err != nil {
		return err
	}
	h, err := hiddenOf(b, encMember)
	c.enc = h[encMember]
	return err
}

func (r Run) MarshalJSON() ([]byte, error) {
	type plain Run
	return marshalWith(plain(r), map[string]string{encMember: r.enc})
}

func (r *Run) UnmarshalJSON(b []byte) error {
	type plain Run
	if err := json.Unmarshal(b, (*plain)(r)); err != nil {
		return err
	}
	h, err := hiddenOf(b, encMember)
	r.enc = h[encMember]
	return err
}

func (g Grade) MarshalJSON() ([]byte, error) {
	type plain Grade
	return marshalWith(plain(g), map[string]string{encMember: g.enc})
}

func (g *Grade) UnmarshalJSON(b []byte) error {
	type plain Grade
	if err := json.Unmarshal(b, (*plain)(g)); err != nil {
		return err
	}
	h, err := hiddenOf(b, encMember)
	g.enc = h[encMember]
	return err
}

func (m Match) MarshalJSON() ([]byte, error) {
	type plain Match
	return marshalWith(plain(m), map[string]string{encMember: m.enc})
}

func (m *Match) UnmarshalJSON(b []byte) error {
	type plain Match
	if err := json.Unmarshal(b, (*plain)(m)); err != nil {
		return err
	}
	h, err := hiddenOf(b, encMember)
	m.enc = h[encMember]
	return err
}

func (r Replay) MarshalJSON() ([]byte, error) {
	type plain Replay
	return marshalWith(plain(r), map[string]string{encMember: r.enc, "app": r.app, "partition": r.partition})
}

func (r *Replay) UnmarshalJSON(b []byte) error {
	type plain Replay
	if err := json.Unmarshal(b, (*plain)(r)); err != nil {
		return err
	}
	h, err := hiddenOf(b, encMember, "app", "partition")
	r.enc, r.app, r.partition = h[encMember], h["app"], h["partition"]
	return err
}
