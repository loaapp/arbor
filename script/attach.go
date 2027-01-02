package script

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// ctx.attach and an outbox entry's attachments (docs/2026-12-26-design-
// attachments.md §8): an actor offers a file it produced to the session's
// participants, and the entry it emits names what it offered.
//
//   - "blob.attach" (a host op of the SDK's ctx.attach) stores the bytes the
//     actor gives as a blob of the session, created by the actor (content
//     addressed: the same bytes are the same blob, so a step that runs again
//     stores and offers nothing twice), or takes a ref of a blob the session
//     holds, and offers it (domain.ArtifactStore.Offer). The offer is the one
//     act that lets a participant download what an actor made
//     (Caller.ReadsBlob). It answers the attachment as an entry names it:
//     {ref, name, mime, bytes}, the type and size the store recorded and the
//     name cleaned.
//   - an emit's "attachments" (ctx.emit(type, body, { attachments })) is
//     checked at the effect: each ref a blob of this session that was offered,
//     named as the store says; the entry's body is the actor's body with
//     "attachments" beside it. A ref the actor did not offer is refused (an
//     entry that names a blob never offers it: the offer is the act, the entry
//     the record of it).
//
// Neither is a recorded call: the store is content addressed and an offer is
// idempotent, so running them again in a step that is retried is the same
// call.

// DefaultAttachBytes is the most one ctx.attach stores (Options.AttachBytes
// unset): the upload ceiling's default.
const DefaultAttachBytes int64 = 15 << 20

// attachArgs is the SDK's blob.attach payload: the ref of a blob the session
// holds, or the content as text or as base64, and the entry's name and the
// type of content the actor gives.
type attachArgs struct {
	Ref    string  `json:"ref"`
	Text   *string `json:"text"`
	Base64 *string `json:"base64"`
	Name   string  `json:"name"`
	Mime   string  `json:"mime"`
}

// attach runs blob.attach.
func (a *activation) attach(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	arts := a.app.loader.opts.Artifacts
	if arts == nil {
		return nil, errNoBlobs
	}
	var in attachArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("attach: %w", err)
	}
	name := domain.CleanAttachmentName(in.Name)
	if name == "" {
		return nil, errors.New("attach: name the file: ctx.attach(content, { name: 'report.csv' })")
	}
	home := a.tc.Session.ID
	ref := in.Ref
	if ref == "" {
		var data []byte
		switch {
		case in.Text != nil:
			data = []byte(*in.Text)
		case in.Base64 != nil:
			var err error
			if data, err = base64.StdEncoding.DecodeString(*in.Base64); err != nil {
				return nil, fmt.Errorf("attach: the bytes are not base64: %w", err)
			}
		default:
			return nil, errors.New("attach: give the content (bytes or text) or the ref of a blob of this session")
		}
		mime := domain.NormalMime(in.Mime)
		if in.Mime != "" && mime == "" {
			return nil, fmt.Errorf("attach: mime %q is not a media type", in.Mime)
		}
		if mime == "" && in.Text != nil {
			mime = "text/plain"
		}
		if mime == "" {
			return nil, errors.New("attach: the bytes need their media type: ctx.attach(bytes, { name, mime: 'image/png' })")
		}
		if len(data) == 0 {
			return nil, errors.New("attach: the content is empty")
		}
		max := a.app.loader.opts.AttachBytes
		if int64(len(data)) > max {
			return nil, domain.New("req.too_large.attachment", fmt.Sprintf("attach: %d bytes is over the %d an actor may attach at once", len(data), max))
		}
		rec, err := arts.Put(ctx, home, mime, data, a.tc.Agent.ID, a.app.loader.opts.Clock.Now())
		if err != nil {
			return nil, fmt.Errorf("attach: %w", err)
		}
		ref = rec.Ref
	}
	off, err := domain.OfferBlob(ctx, arts, a.tc.Session, ref, name)
	if err != nil {
		return nil, fmt.Errorf("attach: %w", err)
	}
	return json.Marshal(off)
}

// errNoBlobs is ctx.attach and an entry's attachments on a node built
// without a blob store (script.Options.Artifacts unset).
var errNoBlobs = errors.New("this node keeps no blobs (script.Options.Artifacts is unset): ctx.attach and an entry's attachments are not available")

// emitAttachment is one attachment an emit names, as the SDK sends it: the
// ref and the name; the type and the size are the store's.
type emitAttachment struct {
	Ref  string `json:"ref"`
	Name string `json:"name"`
}

// withAttachments is the body of an emit with its attachments beside its
// own fields: every ref a blob of the session that was offered, described as
// the store records it, the name cleaned. A body that is not an object (or
// null), that already has "attachments", or names none or too many, is
// refused.
func (e *effects) withAttachments(body json.RawMessage, atts []emitAttachment) (json.RawMessage, error) {
	if len(atts) == 0 {
		return body, nil
	}
	arts := e.a.app.loader.opts.Artifacts
	if arts == nil {
		return nil, errNoBlobs
	}
	if len(atts) > domain.MaxMessageAttachments {
		return nil, fmt.Errorf("emit: an entry names at most %d attachments, not %d", domain.MaxMessageAttachments, len(atts))
	}
	fields := map[string]json.RawMessage{}
	if t := string(body); t != "" && t != "null" {
		if err := json.Unmarshal(body, &fields); err != nil {
			return nil, errors.New("emit: attachments ride in the entry's body, which must be an object to carry them")
		}
	}
	if _, clash := fields["attachments"]; clash {
		return nil, errors.New("emit: the body has its own attachments; name them in the options (ctx.emit(type, body, { attachments })), never in the body")
	}
	home := e.a.tc.Session.ID
	out := make([]domain.OfferedAttachment, 0, len(atts))
	for i, at := range atts {
		if at.Ref == "" {
			return nil, fmt.Errorf("emit: attachments[%d] has no ref", i)
		}
		rec, err := arts.Stat(e.a.ctx, home, at.Ref)
		if err != nil {
			return nil, fmt.Errorf("emit: attachments[%d]: %w", i, err)
		}
		if !rec.Offered {
			return nil, fmt.Errorf("emit: attachments[%d] (%s) was not offered: offer it first with ctx.attach, which is the act that lets a participant download it", i, at.Ref)
		}
		name := domain.CleanAttachmentName(at.Name)
		if name == "" {
			return nil, fmt.Errorf("emit: attachments[%d] has no name", i)
		}
		out = append(out, domain.OfferedAttachment{Ref: rec.Ref, Name: name, Mime: rec.Mime, Bytes: rec.Bytes})
	}
	list, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	fields["attachments"] = list
	return json.Marshal(fields)
}

// withStagedAttachments is a final reply's body with the files the agent
// offered through its attach tool since its last reply
// (domain.StateKeyAttach) beside the ones the reply names itself, a ref
// once, and the staged list cleared from the step's state: the reply that
// carries them is the one that names them. An interim reply (text beside
// calls) takes none, and neither does a body that is not an object; the
// list waits for the final one.
func (e *effects) withStagedAttachments(body json.RawMessage) (json.RawMessage, error) {
	var state map[string]json.RawMessage
	if json.Unmarshal(e.a.currentState(), &state) != nil || len(state[domain.StateKeyAttach]) == 0 {
		return body, nil
	}
	var staged []domain.OfferedAttachment
	if json.Unmarshal(state[domain.StateKeyAttach], &staged) != nil || len(staged) == 0 {
		return body, nil
	}
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(body, &fields) != nil {
		return body, nil
	}
	var interim bool
	_ = json.Unmarshal(fields["interim"], &interim)
	if interim {
		return body, nil
	}
	var list []emitAttachment
	seen := map[string]bool{}
	if raw := fields["attachments"]; len(raw) > 0 {
		var own []emitAttachment
		if err := json.Unmarshal(raw, &own); err != nil {
			return nil, errors.New("emit: attachments of a reply are a list of {ref, name}")
		}
		for _, a := range own {
			seen[a.Ref] = true
			list = append(list, a)
		}
	}
	for _, a := range staged {
		if !seen[a.Ref] {
			seen[a.Ref] = true
			list = append(list, emitAttachment{Ref: a.Ref, Name: a.Name})
		}
	}
	delete(fields, "attachments")
	plain, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	out, err := e.withAttachments(plain, list)
	if err != nil {
		return nil, err
	}
	delete(state, domain.StateKeyAttach)
	next, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	e.state = next
	return out, nil
}
