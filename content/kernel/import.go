package kernel

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ImportSession seals every row of the archive under the scope the import
// states (cmd.Content: the first origin's partition, else the app), with
// the keyed digest of each blob the rows name; the archive as given holds
// plaintext (a node that reads its archive files through the decorators
// reads them opened). The ids the import renames inside a sealed value are
// C4's.
func (s *Store) ImportSession(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	if !s.sealed {
		return s.CoordinationStore.ImportSession(ctx, cmd, now)
	}
	if !s.forkSealed {
		return domain.Session{}, forkRefused("an import")
	}
	return s.importIn(ctx, cmd, now)
}

// importIn is the sealing import C4 turns on (see fork).
func (s *Store) importIn(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	scope, err := scopeOf(cmd.Content, "an import")
	if err != nil {
		return domain.Session{}, err
	}
	if err := s.k.sealArchive(ctx, cmd.Content, scope, &cmd); err != nil {
		return domain.Session{}, err
	}
	ses, err := s.CoordinationStore.ImportSession(ctx, cmd, now)
	if err != nil {
		return ses, err
	}
	return s.k.openSession(ctx, ses)
}

func (k codec) sealArchive(ctx context.Context, owner domain.ContentOwner, scope domain.ScopeKey, cmd *domain.ImportCmd) error {
	a := cmd.Archive
	var err error
	// the session row: the scope is the import's, not the archive's own
	if len(a.Session.Params) > 0 {
		if a.Session.Params, err = k.sealHead(ctx, scope, classParams, a.Session.Params, domain.FieldHead("Definition.Params"), nil, nil); err != nil {
			return err
		}
	}
	if a.Session.Participants, err = k.sealParticipants(ctx, scope, a.Session.Participants); err != nil {
		return err
	}
	if a.Session.Outcome, err = k.sealOutcome(ctx, scope, a.Session.Outcome); err != nil {
		return err
	}
	if len(cmd.Params) > 0 {
		if cmd.Params, err = k.sealHead(ctx, scope, classParams, cmd.Params, domain.FieldHead("Definition.Params"), nil, nil); err != nil {
			return err
		}
	}
	if cmd.Definition != nil {
		d := *cmd.Definition
		if len(d.Params) > 0 {
			if d.Params, err = k.sealHead(ctx, scope, classParams, d.Params, domain.FieldHead("Definition.Params"), nil, nil); err != nil {
				return err
			}
		}
		cmd.Definition = &d
	}
	actors := make([]domain.Agent, len(a.Actors))
	for i, ag := range a.Actors {
		if actors[i], err = k.sealAgent(ctx, owner, ag); err != nil {
			return err
		}
	}
	a.Actors = actors
	entries := make([]domain.LedgerEntry, len(a.Entries))
	for i, e := range a.Entries {
		if entries[i], err = k.sealEntry(ctx, scope, e); err != nil {
			return err
		}
	}
	a.Entries = entries
	mods := make([]domain.ModuleExport, len(a.Modules))
	for i, m := range a.Modules {
		mods[i] = m
		if mods[i].Data, _, err = k.sealPlain(ctx, scope, classExport, m.Data, false); err != nil {
			return err
		}
	}
	a.Modules = mods
	cmd.Archive = a
	return nil
}

// sealEntry seals one archived ledger row as the write that made it would.
func (k codec) sealEntry(ctx context.Context, scope domain.ScopeKey, e domain.LedgerEntry) (domain.LedgerEntry, error) {
	var err error
	if e.Step != nil {
		st := *e.Step
		if st.Entries, st.EntriesDigest, err = k.sealPlain(ctx, scope, classBody, st.Entries, true); err != nil {
			return e, err
		}
		if st.Notes, err = k.sealNotes(ctx, scope, st.Notes); err != nil {
			return e, err
		}
		if st.Projection, err = k.sealProjection(ctx, scope, st.Projection); err != nil {
			return e, err
		}
		e.Step = &st
	}
	switch e.Entry {
	case "message":
		e.Payload, _, err = k.sealPayload(ctx, scope, domain.RecordMessage, e.Kind, e.Payload)
	case "outbox":
		e.Payload, e.PayloadDigest, err = k.sealPayload(ctx, scope, domain.RecordOutbox, e.Kind, e.Payload)
	case "event":
		e.Payload, _, err = k.sealPayload(ctx, scope, domain.RecordEvent, e.Kind, e.Payload)
	}
	return e, err
}

// openSuccessorCall opens a lifecycle call's successor request: the
// params stay sealed in place where the outcome's copy put them.
func (k codec) openSuccessorCall(ctx context.Context, scope domain.ScopeKey, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return raw, nil
	}
	p, ok := obj["params"]
	if !ok {
		return raw, nil
	}
	if _, sealed := sealedString(p); !sealed {
		return raw, nil
	}
	opened, err := k.openWhole(ctx, scope, classSuccessor, p)
	if err != nil {
		return nil, err
	}
	obj["params"] = opened
	return json.Marshal(obj)
}

// sealForkCmd seals what a fork command carries in plaintext: its params
// and the states it overrides.
func (s *Store) sealForkCmd(ctx context.Context, cmd *domain.ForkCmd) error {
	scope, err := scopeOf(cmd.Content, "a fork")
	if err != nil {
		return err
	}
	if len(cmd.Params) > 0 {
		if cmd.Params, err = s.k.sealHead(ctx, scope, classParams, cmd.Params, domain.FieldHead("Definition.Params"), nil, nil); err != nil {
			return err
		}
	}
	if cmd.Definition != nil {
		d := *cmd.Definition
		if len(d.Params) > 0 {
			if d.Params, err = s.k.sealHead(ctx, scope, classParams, d.Params, domain.FieldHead("Definition.Params"), nil, nil); err != nil {
				return err
			}
		}
		cmd.Definition = &d
	}
	if len(cmd.States) > 0 {
		states := make(map[string]json.RawMessage, len(cmd.States))
		for id, st := range cmd.States {
			if states[id], _, err = s.k.sealPlain(ctx, scope, classState, st, false); err != nil {
				return err
			}
		}
		cmd.States = states
	}
	return nil
}
