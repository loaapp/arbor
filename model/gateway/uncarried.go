package gateway

import (
	"encoding/json"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// withoutUncarried is items with each file part (input_file) the provider
// cannot carry (Capabilities.Files) and each image part (input_image) it
// cannot (Capabilities.Images) replaced by a text part that says what it was
// and that this API did not take it, in a user message and in a tool result
// alike. Items are copied, never changed in place: the request is kept for
// the candidates that come after, which may carry them.
func withoutUncarried(items []domain.Item, caps model.Capabilities) []domain.Item {
	if caps.Files && caps.Images {
		return items
	}
	uncarried := func(p domain.Part) bool {
		return (p.Type == domain.PartInputFile && !caps.Files) || (p.Type == domain.PartInputImage && !caps.Images)
	}
	var out []domain.Item
	for i, it := range items {
		switch {
		case it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser && !it.Content.IsString && anyPart(it.Content.Parts, uncarried):
			if out == nil {
				out = append([]domain.Item(nil), items...)
			}
			out[i].Content = domain.Parts(noted(it.Content.Parts, uncarried)...)
		case it.Kind() == domain.ItemFunctionCallResult:
			parts, ok := it.OutputImages()
			if !ok || !anyPart(parts, uncarried) {
				continue
			}
			if out == nil {
				out = append([]domain.Item(nil), items...)
			}
			raw, _ := json.Marshal(noted(parts, uncarried))
			out[i].Output = raw
		}
	}
	if out == nil {
		return items
	}
	return out
}

func anyPart(parts []domain.Part, f func(domain.Part) bool) bool {
	for _, p := range parts {
		if f(p) {
			return true
		}
	}
	return false
}

// noted is parts with each one f names a note in its place.
func noted(parts []domain.Part, f func(domain.Part) bool) []domain.Part {
	out := make([]domain.Part, len(parts))
	for i, p := range parts {
		if f(p) {
			p = domain.Part{Type: domain.PartInputText, Text: note(p)}
		}
		out[i] = p
	}
	return out
}

// note is a part this API does not carry, in words: what it was (its name
// and media type, the media type read from a data URL) and that it was not
// sent.
func note(p domain.Part) string {
	kind, raw := "file", p.File
	if p.Type == domain.PartInputImage {
		kind, raw = "image", p.Image
	}
	what := kind
	if p.Filename != "" {
		what += " " + p.Filename
	}
	var url string
	if json.Unmarshal(raw, &url) == nil && strings.HasPrefix(url, "data:") {
		if mime, _, ok := strings.Cut(strings.TrimPrefix(url, "data:"), ";"); ok && mime != "" {
			what += " (" + mime + ")"
		}
	}
	return "[" + what + " was not sent: this model's API carries no " + kind + "s]"
}
