package gateway

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// withoutUncarried is items with each file part (input_file) the provider
// cannot carry (Capabilities.Files) and each image part (input_image) it
// cannot (Capabilities.Images), or carries only smaller (MaxFileBytes,
// MaxImageBytes: a data URL's decoded size, a part that names a URL or a
// file id has none to measure), replaced by a text part that says what it
// was and why it was not sent, in a user message and in a tool result
// alike. Items are copied, never changed in place: the request is kept for
// the candidates that come after, which may carry them.
func withoutUncarried(items []domain.Item, caps model.Capabilities) []domain.Item {
	if caps.Files && caps.Images && caps.MaxFileBytes == 0 && caps.MaxImageBytes == 0 {
		return items
	}
	uncarried := func(p domain.Part) bool { return uncarriedWhy(p, caps) != "" }
	var out []domain.Item
	for i, it := range items {
		switch {
		case it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser && !it.Content.IsString && anyPart(it.Content.Parts, uncarried):
			if out == nil {
				out = append([]domain.Item(nil), items...)
			}
			out[i].Content = domain.Parts(noted(it.Content.Parts, caps, uncarried)...)
		case it.Kind() == domain.ItemFunctionCallResult:
			parts, ok := it.OutputImages()
			if !ok || !anyPart(parts, uncarried) {
				continue
			}
			if out == nil {
				out = append([]domain.Item(nil), items...)
			}
			raw, _ := json.Marshal(noted(parts, caps, uncarried))
			out[i].Output = raw
		}
	}
	if out == nil {
		return items
	}
	return out
}

// uncarriedWhy says why a part is not sent to this API: "" when it is, else
// "api" (no such parts) or "size" (over the stated limit).
func uncarriedWhy(p domain.Part, caps model.Capabilities) string {
	switch p.Type {
	case domain.PartInputFile:
		if !caps.Files {
			return "api"
		}
		if n, ok := dataSize(p.File); ok && caps.MaxFileBytes > 0 && n > caps.MaxFileBytes {
			return "size"
		}
	case domain.PartInputImage:
		if !caps.Images {
			return "api"
		}
		if n, ok := dataSize(p.Image); ok && caps.MaxImageBytes > 0 && n > caps.MaxImageBytes {
			return "size"
		}
	}
	return ""
}

// dataSize is the decoded size of a base64 data URL; ok is false for
// anything else (a URL, a file id, a handle).
func dataSize(raw json.RawMessage) (int64, bool) {
	var url string
	if json.Unmarshal(raw, &url) != nil || !strings.HasPrefix(url, "data:") {
		return 0, false
	}
	meta, data, ok := strings.Cut(url, ",")
	if !ok || !strings.HasSuffix(meta, ";base64") {
		return 0, false
	}
	n := int64(len(data)) / 4 * 3
	if strings.HasSuffix(data, "==") {
		n -= 2
	} else if strings.HasSuffix(data, "=") {
		n--
	}
	return n, true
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
func noted(parts []domain.Part, caps model.Capabilities, f func(domain.Part) bool) []domain.Part {
	out := make([]domain.Part, len(parts))
	for i, p := range parts {
		if f(p) {
			p = domain.Part{Type: domain.PartInputText, Text: note(p, caps)}
		}
		out[i] = p
	}
	return out
}

// note is a part this API does not send, in words: what it was (its name
// and media type, the media type read from a data URL, the size when it
// was the reason) and why it was not sent.
func note(p domain.Part, caps model.Capabilities) string {
	kind, raw, limit := "file", p.File, caps.MaxFileBytes
	if p.Type == domain.PartInputImage {
		kind, raw, limit = "image", p.Image, caps.MaxImageBytes
	}
	what := kind
	if p.Filename != "" {
		what += " " + p.Filename
	}
	size := uncarriedWhy(p, caps) == "size"
	var url string
	if json.Unmarshal(raw, &url) == nil && strings.HasPrefix(url, "data:") {
		if mime, _, ok := strings.Cut(strings.TrimPrefix(url, "data:"), ";"); ok && mime != "" {
			detail := mime
			if n, ok := dataSize(raw); ok && size {
				detail += fmt.Sprintf(", %d bytes", n)
			}
			what += " (" + detail + ")"
		}
	}
	if size {
		return fmt.Sprintf("[%s was not sent: over this model's limit of %d bytes per %s]", what, limit, kind)
	}
	return "[" + what + " was not sent: this model's API carries no " + kind + "s]"
}
