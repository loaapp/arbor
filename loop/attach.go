package loop

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
)

// What the model is handed of an attachment, for the turn
// (docs/2026-12-26-design-attachments.md §6): a user item and a tool result
// hold a file by its handle (an input_image or input_file part naming an
// artifact: journaled, never bytes). On each model call resolveAttachments
// turns every handle of the turn the item belongs to into what the provider
// takes, the bytes of the file, and every handle of an earlier turn into
// nothing (the index line the user item's text already carries, or the index
// part of a result), which the model follows with read where it wants the
// file again. The function is pure in the journal and the store, so a
// replay and a fork send what the original sent, and the bytes of two calls
// of one turn are identical, which is what the provider's prompt cache keys on.

// attachmentRef is a part's artifact handle, or ok false for a part that
// names no artifact (a URL or a data URL: another caller's image, sent as it
// is).
func attachmentRef(p domain.Part) (ref domain.ImageRef, ok bool) {
	raw := p.Image
	if p.Type == domain.PartInputFile {
		raw = p.File
	}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &ref) != nil || ref.Artifact == "" {
		return domain.ImageRef{}, false
	}
	return ref, true
}

// resolver reads the store on behalf of one request.
type resolver struct {
	arts   domain.ArtifactStore
	inline int64 // the text cap (attachments.inline_bytes)
}

// resolved is what one handle comes to on a call: the parts the provider is
// sent and the parts the exchange record keeps in their place (the same, but
// for the binary ones, which are a reference with the size and the digest of
// the bytes).
type resolved struct {
	send, record []domain.Part
}

// resolveAttachments is items as the provider is sent them, and as the
// exchange records them (the same items, a binary part held by its reference
// and digest there, so the record never holds a photo a second time). epochs
// say which turn each item belongs to (nil: all of them the current turn's);
// an item of an epoch before current is of an earlier turn. Items are copied,
// never changed in place.
//
// Two rules beyond the turn's (§6.2): the last attachment part of the turn is
// marked as a prompt cache breakpoint, so a provider that caches keeps the
// file and everything before it for the rest of the turn; and a reasoning
// item a provider bound to the content before it (Anthropic's thinking
// blocks) is left out once an attachment of its own turn has become an index
// line, since the content it was bound to has changed and the provider would
// refuse the block (the turn boundary's refusal never has to happen).
func (r *run) resolveAttachments(ctx context.Context, items []domain.Item, epochs []int64, current int64, withBytes bool) (send, record []domain.Item) {
	rs := resolver{arts: r.e.cfg.Artifacts, inline: r.cfg.attach.InlineBytesOrDefault()}
	outS, outR := make([]domain.Item, 0, len(items)), make([]domain.Item, 0, len(items))
	changed := map[int64]bool{} // the epochs of earlier turns that held a handle the model was once sent bytes for
	touched := false
	lastItem, lastPart := -1, -1 // the turn's last attachment part: its item's place in outS, its place in the item
	for i, it := range items {
		epoch := current
		if i < len(epochs) {
			epoch = epochs[i]
		}
		old := epoch < current || !withBytes
		if old && it.Kind() == domain.ItemReasoning && changed[epoch] && boundReasoning(it) {
			touched = true
			continue
		}
		s, c := it, it
		switch it.Kind() {
		case domain.ItemMessage:
			if it.Role == domain.RoleUser && !it.Content.IsString {
				if sp, rp, last, held := rs.userParts(ctx, it.Content.Parts, !old); held {
					touched = true
					s.Content, c.Content = domain.Parts(sp...), domain.Parts(rp...)
					if old {
						changed[epoch] = true
					} else if last >= 0 {
						lastItem, lastPart = len(outS), last
					}
				}
			}
		case domain.ItemFunctionCallResult:
			if parts, ok := it.OutputImages(); ok {
				if sp, rp, held := rs.resultParts(ctx, parts, !old); held {
					touched = true
					s.Output, c.Output = mustJSON(sp), mustJSON(rp)
					if old {
						changed[epoch] = true
					}
				}
			} else if old && placeholderOutput(it) {
				changed[epoch] = true
			}
		}
		outS, outR = append(outS, s), append(outR, c)
	}
	if !touched {
		return items, items
	}
	if lastItem >= 0 {
		// the turn's last attachment is where the provider's cache may keep
		// the prefix: the file and everything before it, for the turn's
		// remaining calls
		mark := &domain.PromptCacheBreakpoint{Mode: domain.CacheWithDefaults}
		outS[lastItem].Content.Parts[lastPart].PromptCacheBreakpoint = mark
		outR[lastItem].Content.Parts[lastPart].PromptCacheBreakpoint = mark
	}
	return outS, outR
}

// userParts resolves the handles of a user item's parts: bytes says the item
// is of the current turn (an earlier turn's handle is nothing, the text
// carries its index line). last is the index in the results of the last part a
// handle came to, -1 for none; held says the item held a handle at all (an
// item without one is sent as it is).
func (rs resolver) userParts(ctx context.Context, parts []domain.Part, bytes bool) (send, record []domain.Part, last int, held bool) {
	last = -1
	for _, p := range parts {
		ref, ok := attachmentRef(p)
		if !ok {
			send, record = append(send, p), append(record, p)
			continue
		}
		held = true
		if !bytes {
			continue
		}
		res := rs.resolve(ctx, p.Type, ref)
		send, record = append(send, res.send...), append(record, res.record...)
		last = len(send) - 1
	}
	return send, record, last, held
}

// resultParts resolves the handles of a tool result's parts. An earlier
// turn's handle is one index part in its place (there is no text line to
// carry it).
func (rs resolver) resultParts(ctx context.Context, parts []domain.Part, bytes bool) (send, record []domain.Part, held bool) {
	for _, p := range parts {
		ref, ok := attachmentRef(p)
		if !ok {
			send, record = append(send, p), append(record, p)
			continue
		}
		held = true
		if !bytes {
			note := domain.Part{Type: domain.PartInputText, Text: earlierLine(p.Type, ref)}
			send, record = append(send, note), append(record, note)
			continue
		}
		res := rs.resolve(ctx, p.Type, ref)
		send, record = append(send, res.send...), append(record, res.record...)
	}
	return send, record, held
}

// earlierLine is the index entry of a result's file from an earlier turn.
func earlierLine(partType string, ref domain.ImageRef) string {
	kind := "image"
	if partType == domain.PartInputFile {
		kind = "file"
	}
	what := kind
	if ref.Name != "" {
		what += " " + ref.Name
	}
	if ref.MIME != "" {
		what += ": " + ref.MIME
	}
	return "[" + what + ", ref " + ref.Artifact + ", from an earlier turn: not sent again]"
}

// resolve is what one handle comes to on this turn.
func (rs resolver) resolve(ctx context.Context, partType string, ref domain.ImageRef) resolved {
	note := func(text string) resolved {
		p := domain.Part{Type: domain.PartInputText, Text: text}
		return resolved{send: []domain.Part{p}, record: []domain.Part{p}}
	}
	name := ref.Name
	if name == "" {
		name = ref.Artifact
	}
	mime := strings.ToLower(ref.MIME)
	if mime != "" && !readable(mime) && !isImage(mime) && mime != "application/pdf" {
		// a type no provider takes: said, not read
		return note(cannotRead(name, mime, ref))
	}
	var data []byte
	var got string
	if rs.arts != nil {
		if a, b, err := rs.arts.Get(ctx, ref.Scope, ref.Artifact); err == nil {
			data, got = b, a.Mime
		}
	}
	if data == nil {
		return note("[attachment " + name + ": unavailable, ref " + ref.Artifact + "]")
	}
	if got != "" {
		mime = strings.ToLower(got)
	}
	if ref.Text {
		// a conversion's derived blob: its text, whatever it was recorded as
		mime = "text/plain"
	}
	if mime == "" && partType == domain.PartInputImage {
		mime = "image/png"
	}
	switch {
	case isImage(mime):
		url, _ := json.Marshal("data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data))
		return resolved{
			send:   []domain.Part{{Type: domain.PartInputImage, Image: url}},
			record: []domain.Part{{Type: domain.PartInputImage, Image: recordRef(ref, mime, data)}},
		}
	case mime == "application/pdf":
		url, _ := json.Marshal("data:application/pdf;base64," + base64.StdEncoding.EncodeToString(data))
		return resolved{
			send:   []domain.Part{{Type: domain.PartInputFile, File: url, Filename: name}},
			record: []domain.Part{{Type: domain.PartInputFile, File: recordRef(ref, mime, data), Filename: name}},
		}
	}
	if !readable(mime) {
		return note(cannotRead(name, mime, ref))
	}
	p := domain.Part{Type: domain.PartInputText, Text: textFrame(name, mime, ref.Artifact, data, rs.inline)}
	return resolved{send: []domain.Part{p}, record: []domain.Part{p}}
}

// cannotRead is the line for a type the model cannot take.
func cannotRead(name, mime string, ref domain.ImageRef) string {
	return fmt.Sprintf("[attachment %s: %s, %d bytes, ref %s: the model cannot read this type; a tool can open it]", name, mime, ref.Bytes, ref.Artifact)
}

// recordRef is a binary part as the exchange records it: the reference, the
// type, the size and the SHA-256 of the bytes it stands for.
func recordRef(ref domain.ImageRef, mime string, data []byte) json.RawMessage {
	sum := sha256.Sum256(data)
	return mustJSON(map[string]any{"ref": ref.Artifact, "mime": mime, "bytes": len(data), "sha256": hex.EncodeToString(sum[:])})
}

// textFrame is a text attachment as the model reads it: a header naming it,
// then its content up to the cap, with a note where the cap cut it.
func textFrame(name, mime, ref string, data []byte, limit int64) string {
	head := fmt.Sprintf("[attachment %s, %s, %d bytes]\n", name, mime, len(data))
	if int64(len(data)) <= limit {
		return head + string(data)
	}
	cut := int(limit)
	for cut > 0 && !utf8.RuneStart(data[cut]) {
		cut--
	}
	return head + string(data[:cut]) + fmt.Sprintf("\n[the first %d of %d bytes; read {\"ref\":%q,\"offset\":%d} brings the rest]", cut, len(data), ref, cut)
}

// isImage says a provider takes the type as an image.
func isImage(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// readable says the type's bytes are text.
func readable(mime string) bool {
	mime, _, _ = strings.Cut(mime, ";")
	return strings.HasPrefix(mime, "text/") || mime == "application/json" || strings.HasSuffix(mime, "+json") ||
		mime == "application/xml" || strings.HasSuffix(mime, "+xml") || mime == "application/yaml"
}

// placeholderOutput says a result's output is the placeholder of a large
// result (memory.go): the model read it whole on the turn it was produced in.
func placeholderOutput(it domain.Item) bool {
	return strings.HasPrefix(strings.TrimSpace(it.OutputText()), `{"kind":"tool_result"`)
}

// boundReasoning says a reasoning item came from a provider that binds it to
// the content before it.
func boundReasoning(it domain.Item) bool {
	var s struct {
		Provider string `json:"provider"`
	}
	return len(it.ProviderData) > 0 && json.Unmarshal(it.ProviderData, &s) == nil && s.Provider == "anthropic"
}
