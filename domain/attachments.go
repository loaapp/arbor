package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Chat attachments (docs/2026-12-26-design-attachments.md): a file a person
// puts on a turn is a blob the session holds (the artifact store), named by
// the user message's payload.attachments. A root declares what it accepts
// (AgentDef.Accepts; declaring none refuses), the node keeps a ceiling list
// of the types no root may exceed (AttachmentSettings.Types), and an
// upload's bytes are sniffed against the type it declares.

// Codes of the attachment checks.
const (
	// CodeAttachments is a message's attachments refused by what the
	// actor declares (or the node's ceiling): its details say which field
	// and why (DetailNotAccepted, DetailType, DetailCeiling,
	// DetailMaxBytes, DetailMaxCount).
	CodeAttachments = "req.invalid.attachments"
	// CodeAttachmentType is an upload whose declared type contradicts its
	// bytes, or whose type is outside the node's ceiling list.
	CodeAttachmentType = "req.invalid.attachment_type"
	// CodeLimitAttachments is a session's uploads past
	// attachments.session_bytes (category limit).
	CodeLimitAttachments = "limit.attachments"
	// CodeAttachmentURL is a url a node would not fetch for an attachment: not
	// https, a name or redirect that reaches an address the egress guard
	// refuses, a host that does not answer 200, a file that is not one
	// (docs/2026-12-26-design-attachments.md §7).
	CodeAttachmentURL = "req.invalid.attachment_url"
	// CodeAttachmentFetchOff is a url part where attachments.fetch_urls is
	// not on: the node fetches no url for anyone until an operator says so.
	CodeAttachmentFetchOff = "req.invalid.attachment_fetch_off"
	// CodeAttachmentURLTooLarge is a fetched body past the size allowed, stopped
	// mid-stream (category limit).
	CodeAttachmentURLTooLarge = "limit.attachment_url"
	// CodeAttachmentFetchUnavailable is a url that could not be fetched now
	// (unreachable, timed out, no fetcher on this node): retryable.
	CodeAttachmentFetchUnavailable = "unavailable.attachment_fetch"
)

// Detail codes of CodeAttachments.
const (
	DetailNotAccepted = "not_accepted"
	DetailType        = "type"
	DetailCeiling     = "ceiling"
	DetailMaxBytes    = "max_bytes"
	DetailMaxCount    = "max_count"
	// DetailModelCannotTake is a declared type the app's model cannot take:
	// a candidate whose API carries neither it nor a converter covers it
	// (the revision check).
	DetailModelCannotTake = "model_cannot_take"
)

// MaxMessageAttachments is the most attachments one message may name: the
// ceiling of a root's max_count.
const MaxMessageAttachments = 32

// maxAttachmentName is the longest filename a reference keeps, in bytes.
const maxAttachmentName = 255

// DefaultAttachmentSessionBytes is attachments.session_bytes unset: how much
// a session's uploads may total.
const DefaultAttachmentSessionBytes int64 = 256 << 20

// DefaultAttachmentInlineBytes is attachments.inline_bytes unset: how much of
// a text attachment the loop puts in the model's request as text.
const DefaultAttachmentInlineBytes int64 = 64 << 10

// DefaultResultThresholdBytes is attachments.result_threshold_bytes unset: the
// size past which a tool result is stored once as a blob and, after the turn
// it was produced in, read from an index entry (the loop's placeholder).
const DefaultResultThresholdBytes int64 = 4 << 10

// Scan-failure policy (attachments.scan_fail): what an upload does when a
// scanner cannot answer.
const (
	ScanFailClosed = "closed" // the upload is refused as unavailable (the default)
	ScanFailOpen   = "open"   // the file is stored as it came, the scanner skipped
)

// DefaultAttachmentConvertBytes is attachments.convert_bytes unset: the most
// a conversion may total.
const DefaultAttachmentConvertBytes int64 = 1 << 20

// DefaultAttachmentConvertTimeout is attachments.convert_timeout unset: how
// long a converter may take for one file.
func DefaultAttachmentConvertTimeout() time.Duration { return 30 * time.Second }

// DefaultAttachmentTypes is the node's ceiling list when attachments.types
// is unset: the types no root may exceed. SVG and HTML are off it (script
// carriers a provider does not take as an image); an operator widens it.
func DefaultAttachmentTypes() []string {
	return []string{
		"image/png", "image/jpeg", "image/gif", "image/webp",
		"application/pdf",
		"text/plain", "text/markdown", "text/csv", "application/json",
	}
}

// AcceptsDecl is what a root declares it accepts on a user message (the
// SDK's agent(...).accepts({ types, maxBytes, maxCount }), AgentDef.Accepts).
// Types are media types, exact ("application/pdf") or a family
// ("image/*"); MaxBytes bounds one attachment (0: the node's upload
// ceiling); MaxCount how many one message names (0: MaxMessageAttachments).
type AcceptsDecl struct {
	Types    []string `json:"types"`
	MaxBytes int64    `json:"max_bytes,omitempty"`
	MaxCount int      `json:"max_count,omitempty"`
}

// CountOrDefault is the most attachments one message may name.
func (a AcceptsDecl) CountOrDefault() int {
	if a.MaxCount <= 0 {
		return MaxMessageAttachments
	}
	return a.MaxCount
}

var typePatternRE = regexp.MustCompile(`^[a-z][a-z0-9!#$&^_.+-]*/([a-z0-9][a-z0-9!#$&^_.+-]*|\*)$`)

// typePatternDetail checks one media type pattern (exact, or a family:
// image/*). "*/*" is no pattern: say the types.
func typePatternDetail(field, t string) *Detail {
	if !typePatternRE.MatchString(t) {
		d := FieldDetail(field, "format.mime", fmt.Sprintf("%q is not a media type (type/subtype, lower-case) or a family (image/*)", t))
		return &d
	}
	return nil
}

func acceptsDetails(field string, a *AcceptsDecl) []Detail {
	if a == nil {
		return nil
	}
	var out []Detail
	if len(a.Types) == 0 {
		out = append(out, FieldDetail(field+".types", "required", "accepts names at least one media type (image/*, application/pdf); declare none to refuse attachments"))
	}
	seen := map[string]bool{}
	for i, t := range a.Types {
		at := fmt.Sprintf("%s.types[%d]", field, i)
		if d := typePatternDetail(at, t); d != nil {
			out = append(out, *d)
			continue
		}
		if seen[t] {
			out = append(out, FieldDetail(at, "duplicate", fmt.Sprintf("%q is listed twice", t)))
		}
		seen[t] = true
	}
	if a.MaxBytes < 0 {
		out = append(out, FieldDetail(field+".max_bytes", "min", "at least 0 (0: the node's upload ceiling)"))
	}
	if a.MaxCount < 0 || a.MaxCount > MaxMessageAttachments {
		out = append(out, FieldDetail(field+".max_count", "range", fmt.Sprintf("0 to %d (0: %d)", MaxMessageAttachments, MaxMessageAttachments)))
	}
	return out
}

// AttachmentSettings is the attachments section of the configuration
// (attachments.*): the node's ceiling list of types, its scanner and converter bounds (environment-only) and
// the bytes a session's uploads may total.
type AttachmentSettings struct {
	// Types is the ceiling list: the types no root may exceed and no upload
	// may be outside; empty: DefaultAttachmentTypes.
	Types []string `json:"types,omitempty" arbor:"scope=env"`
	// SessionBytes caps the total bytes of what a session's participants
	// upload; 0: DefaultAttachmentSessionBytes.
	SessionBytes int64 `json:"session_bytes,omitempty" arbor:""`
	// InlineBytes is how much of a text attachment the model reads as text
	// on the turn it arrives in (the head, with a note that read reaches the
	// rest); 0: DefaultAttachmentInlineBytes. Pinned on the session.
	InlineBytes int64 `json:"inline_bytes,omitempty" arbor:""`
	// ResultThresholdBytes is the size past which a tool result is kept as a
	// blob and the journal holds an index entry (the turn it was produced in
	// reads it whole); 0: DefaultResultThresholdBytes. Pinned on the session.
	ResultThresholdBytes int64 `json:"result_threshold_bytes,omitempty" arbor:""`
	// ScanFail is what an upload does when a scanner cannot answer: closed
	// (the default) refuses it as unavailable, open stores it unscanned.
	ScanFail string `json:"scan_fail,omitempty" arbor:"scope=env"`
	// ConvertBytes is the most a converter's result may total (the text
	// the model is given of a file it cannot read); 0:
	// DefaultAttachmentConvertBytes. Pinned on the session.
	ConvertBytes int64 `json:"convert_bytes,omitempty" arbor:"scope=env"`
	// ConvertTimeout is how long a converter may take for one file; 0:
	// DefaultAttachmentConvertTimeout. Pinned on the session.
	ConvertTimeout Duration `json:"convert_timeout,omitempty" arbor:"scope=env"`
	// FetchURLs lets the node fetch a url a client names for an attachment
	// (an A2A url part), through the egress guard; off (the default) refuses
	// every url part, and nothing is fetched.
	FetchURLs bool `json:"fetch_urls,omitempty" arbor:"scope=env"`
}

// FetchURLsOrDefault says whether url parts are fetched.
func (a *AttachmentSettings) FetchURLsOrDefault() bool { return a != nil && a.FetchURLs }

// ScanFailOrDefault is the scan-failure policy in force.
func (a *AttachmentSettings) ScanFailOrDefault() string {
	if a == nil || a.ScanFail == "" {
		return ScanFailClosed
	}
	return a.ScanFail
}

// ConvertBytesOrDefault is the conversion bound in force.
func (a *AttachmentSettings) ConvertBytesOrDefault() int64 {
	if a == nil || a.ConvertBytes <= 0 {
		return DefaultAttachmentConvertBytes
	}
	return a.ConvertBytes
}

// ConvertTimeoutOrDefault is the converter's deadline in force.
func (a *AttachmentSettings) ConvertTimeoutOrDefault() time.Duration {
	if a == nil || a.ConvertTimeout <= 0 {
		return DefaultAttachmentConvertTimeout()
	}
	return time.Duration(a.ConvertTimeout)
}

// InlineBytesOrDefault is the text cap in force.
func (a *AttachmentSettings) InlineBytesOrDefault() int64 {
	if a == nil || a.InlineBytes <= 0 {
		return DefaultAttachmentInlineBytes
	}
	return a.InlineBytes
}

// ResultThresholdOrDefault is the tool-result threshold in force.
func (a *AttachmentSettings) ResultThresholdOrDefault() int64 {
	if a == nil || a.ResultThresholdBytes <= 0 {
		return DefaultResultThresholdBytes
	}
	return a.ResultThresholdBytes
}

// TypesOrDefault is the ceiling list in force.
func (a *AttachmentSettings) TypesOrDefault() []string {
	if a == nil || len(a.Types) == 0 {
		return DefaultAttachmentTypes()
	}
	return a.Types
}

// SessionBytesOrDefault is the session total in force.
func (a *AttachmentSettings) SessionBytesOrDefault() int64 {
	if a == nil || a.SessionBytes <= 0 {
		return DefaultAttachmentSessionBytes
	}
	return a.SessionBytes
}

func (a AttachmentSettings) details(prefix string) []Detail {
	var out []Detail
	for i, t := range a.Types {
		if d := typePatternDetail(fmt.Sprintf("%s.types[%d]", prefix, i), t); d != nil {
			out = append(out, *d)
		}
	}
	if a.SessionBytes < 0 {
		out = append(out, FieldDetail(prefix+".session_bytes", "min", "at least 0 (0: the default)"))
	}
	if a.InlineBytes < 0 {
		out = append(out, FieldDetail(prefix+".inline_bytes", "min", "at least 0 (0: the default)"))
	}
	if a.ResultThresholdBytes < 0 {
		out = append(out, FieldDetail(prefix+".result_threshold_bytes", "min", "at least 0 (0: the default)"))
	}
	switch a.ScanFail {
	case "", ScanFailClosed, ScanFailOpen:
	default:
		out = append(out, FieldDetail(prefix+".scan_fail", "enum", fmt.Sprintf("unknown policy %q; want closed or open", a.ScanFail)))
	}
	if a.ConvertBytes < 0 {
		out = append(out, FieldDetail(prefix+".convert_bytes", "min", "at least 0 (0: the default)"))
	}
	if a.ConvertTimeout < 0 {
		out = append(out, FieldDetail(prefix+".convert_timeout", "min", "at least 0 (0: the default)"))
	}
	return out
}

// Attachment is one typed reference on a user message
// (payload.attachments[i]): the blob's ref, the person's filename (per
// message, not on the blob: two names of one content are one blob and two
// references) and an optional type hint; the blob's recorded type decides.
type Attachment struct {
	Ref  string `json:"ref"`
	Name string `json:"name"`
	Mime string `json:"mime,omitempty"`
}

const attachmentsField = "payload.attachments"

// AttachmentsOf reads a user message's payload.attachments: absent or null
// is none. Each entry is {ref, name, mime?} and nothing else; the name is
// cleaned as a filename (CleanAttachmentName) and must not be empty after;
// a mime must be a media type and is kept lower-case without parameters.
// Every refusal is req.invalid.params with the entry's field.
func AttachmentsOf(payload json.RawMessage) ([]Attachment, error) {
	var body struct {
		Attachments json.RawMessage `json:"attachments"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil, Invalid("payload must be a JSON object", FieldDetail("payload", "format.object", err.Error()))
	}
	raw := bytes.TrimSpace(body.Attachments)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, Invalid("payload.attachments is a list of {ref, name, mime?}", FieldDetail(attachmentsField, "type.array", "a list of attachments: {ref, name, mime?}, the ref an upload returned"))
	}
	out := make([]Attachment, 0, len(entries))
	for i, e := range entries {
		at := fmt.Sprintf("%s[%d]", attachmentsField, i)
		var a Attachment
		dec := json.NewDecoder(bytes.NewReader(e))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&a); err != nil {
			return nil, Invalid("an attachment is {ref, name, mime?}", FieldDetail(at, "type.object", err.Error()))
		}
		if a.Ref == "" {
			return nil, Invalid("an attachment names a ref", FieldDetail(at+".ref", "required", "the ref an upload returned"))
		}
		a.Name = CleanAttachmentName(a.Name)
		if a.Name == "" {
			return nil, Invalid("an attachment names a file", FieldDetail(at+".name", "required", "the file's name, without a path"))
		}
		if a.Mime != "" {
			mt, _, err := mime.ParseMediaType(a.Mime)
			if err != nil || !strings.Contains(mt, "/") {
				return nil, Invalid("an attachment's mime is a media type", FieldDetail(at+".mime", "format.mime", fmt.Sprintf("%q is not a media type", a.Mime)))
			}
			a.Mime = mt
		}
		out = append(out, a)
	}
	return out, nil
}

// CleanAttachmentName makes a person's filename safe to keep and show: the
// last path element only, control characters removed, at most 255 bytes
// (cut on a character).
func CleanAttachmentName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if len(name) > maxAttachmentName {
		name = name[:maxAttachmentName]
		for !utf8.ValidString(name) {
			name = name[:len(name)-1]
		}
	}
	return name
}

// NormalMime is a media type as compared and stored: the type and subtype
// in lower case, parameters dropped; "" when it is not one.
func NormalMime(s string) string {
	mt, _, err := mime.ParseMediaType(s)
	if err != nil || !strings.Contains(mt, "/") {
		return ""
	}
	return mt
}

// MimeMatches says whether a media type is one of the patterns (exact, or a
// family: image/*).
func MimeMatches(patterns []string, mimeType string) bool {
	mt := NormalMime(mimeType)
	if mt == "" {
		return false
	}
	family := mt[:strings.Index(mt, "/")+1] + "*"
	for _, p := range patterns {
		if p == mt || p == family {
			return true
		}
	}
	return false
}

// signatures are the magic numbers of the binary types the node knows.
var signatures = []struct {
	mime  string
	match func(b []byte) bool
}{
	{"application/pdf", func(b []byte) bool { return bytes.HasPrefix(b, []byte("%PDF-")) }},
	{"image/png", func(b []byte) bool { return bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) }},
	{"image/jpeg", func(b []byte) bool { return bytes.HasPrefix(b, []byte("\xff\xd8\xff")) }},
	{"image/gif", func(b []byte) bool {
		return bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
	}},
	{"image/webp", func(b []byte) bool {
		return len(b) >= 12 && bytes.HasPrefix(b, []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP"))
	}},
}

func refuseAttachmentType(reason string, details ...Detail) error {
	return New(CodeAttachmentType, reason).WithDetails(details...)
}

// SniffAttachment checks the type an upload declares against its bytes and
// returns the type to store (the declared one, lower-case, without
// parameters): a declared type contradicted by the bytes is
// req.invalid.attachment_type, never corrected. The bytes are read by a
// magic-number table for PDF, PNG, JPEG, GIF and WebP, and by
// http.DetectContentType for the rest: a file with a known signature must be
// declared as that type; a text file (which DetectContentType cannot tell a
// CSV, Markdown or JSON from) must be declared as some text type, JSON valid;
// a binary with no known signature is contradicted by no declared type
// except the ones that name a signature.
func SniffAttachment(declared string, data []byte) (string, error) {
	want := NormalMime(declared)
	if want == "" {
		return "", refuseAttachmentType("the upload's Content-Type is not a media type",
			FieldDetail("content_type", "format.mime", fmt.Sprintf("%q is not a media type", declared)))
	}
	mismatch := func(found string) error {
		return refuseAttachmentType(fmt.Sprintf("the upload says %s and its bytes say %s", want, found),
			FieldDetail("content_type", "mismatch", fmt.Sprintf("declared %s, sniffed %s", want, found)))
	}
	for _, s := range signatures {
		if s.match(data) {
			if want != s.mime {
				return "", mismatch(s.mime)
			}
			return want, nil
		}
	}
	// no known signature: the declared type may not name one
	for _, s := range signatures {
		if want == s.mime {
			return "", mismatch("a file that is not " + s.mime)
		}
	}
	sniffed := NormalMime(http.DetectContentType(data))
	textual := strings.HasPrefix(sniffed, "text/") || sniffed == "application/json"
	switch {
	case want == "application/json":
		if !json.Valid(data) {
			return "", mismatch("text that is not JSON")
		}
	case strings.HasPrefix(want, "text/") && !textual:
		return "", mismatch(sniffed)
	}
	return want, nil
}

// OfferedAttachment is one file an actor offered, as an outbox entry names it
// (an entry's body "attachments", docs/2026-12-26-design-attachments.md §8):
// the blob's ref, the file's name, and the type and size the store recorded.
// A participant downloads it with the ref (GET .../artifacts/{ref}) while the
// blob stays offered.
type OfferedAttachment struct {
	Ref   string `json:"ref"`
	Name  string `json:"name"`
	Mime  string `json:"mime"`
	Bytes int64  `json:"bytes"`
}

// OfferBlob offers a blob the session already holds, by its ref, under a
// name: the one path every offer takes (the script host's ctx.attach of a
// ref, the agent's attach tool). It refuses what is not a file of the
// agent's own making to give: a blob of no such session (not found), the
// platform's own record (a model exchange, a step's state), and a file a
// participant of the session uploaded, which is theirs already. The answer
// is the entry's description of it, from what the store recorded.
func OfferBlob(ctx context.Context, arts ArtifactStore, s Session, ref, name string) (OfferedAttachment, error) {
	name = CleanAttachmentName(name)
	if name == "" {
		return OfferedAttachment{}, New(CodeAttachments, "name the file the person will download")
	}
	rec, err := arts.Stat(ctx, s.ID, ref)
	if err != nil {
		return OfferedAttachment{}, err
	}
	if rec.Mime == ExchangeMIME || rec.Mime == StateMIME {
		return OfferedAttachment{}, New(CodeAttachments, ref+" is the platform's own record, not a file to offer")
	}
	for _, p := range s.Participants {
		if rec.CreatedBy != "" && p.Subject == rec.CreatedBy {
			return OfferedAttachment{}, New(CodeAttachments, ref+" was uploaded by a participant of this conversation: they have it already, and it is not yours to offer")
		}
	}
	if err := arts.Offer(ctx, s.ID, rec.Ref); err != nil {
		return OfferedAttachment{}, err
	}
	return OfferedAttachment{Ref: rec.Ref, Name: name, Mime: rec.Mime, Bytes: rec.Bytes}, nil
}

// GuessAttachmentType is the type of bytes whose sender named none: the
// magic-number table's, else what http.DetectContentType says, lower-case
// without parameters ("application/octet-stream" for bytes it cannot tell).
func GuessAttachmentType(data []byte) string {
	for _, s := range signatures {
		if s.match(data) {
			return s.mime
		}
	}
	if mt := NormalMime(http.DetectContentType(data)); mt != "" {
		return mt
	}
	return "application/octet-stream"
}
