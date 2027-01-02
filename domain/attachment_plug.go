package domain

import (
	"bytes"
	"context"
	"io"
	"strings"
	"unicode/utf8"
)

// The attachment plug points (docs/2026-12-26-design-attachments.md §15): a
// scanner that sees an upload before it is stored, and a converter that turns
// a file the model cannot read into text the model can, once, when the
// message that names it is consumed. Each is an interface here, a With…
// option on the root, a contract suite, and a built-in default that needs no
// configuration and does no network I/O (§15.5).

// Codes of the plug points.
const (
	// CodeAttachmentRefused is an upload a scanner refused: the scanner's
	// reason is the error's, the scanner's name a detail.
	CodeAttachmentRefused = "req.invalid.attachment_refused"
	// CodeScannerUnavailable is a scanner that could not answer; the upload
	// fails closed unless attachments.scan_fail says open.
	CodeScannerUnavailable = "unavailable.attachment_scanner"
	// CodeScannerInvalid is a scanner's answer that is no verdict (an
	// unknown action, a replacement with no bytes).
	CodeScannerInvalid = "internal.attachment_scanner"
	// CodeConverterUnavailable is a converter that could not answer.
	CodeConverterUnavailable = "unavailable.attachment_converter"
	// CodeConvertTooLarge is a conversion over attachments.convert_bytes.
	CodeConvertTooLarge = "limit.attachment_convert"
	// CodeConverterInvalid is a converter's answer the node cannot use (no
	// parts, a part that is not the text asked for).
	CodeConverterInvalid = "internal.attachment_converter"
)

// Where a scanned file came from (AttachmentCandidate.Source).
const (
	AttachmentFromUpload = "upload"
	AttachmentFromA2ARaw = "a2a_raw"
	AttachmentFromURL    = "fetched_url"
)

// A scanner's verdict (AttachmentVerdict.Action).
const (
	AttachmentAllow   = "allow"
	AttachmentRefuse  = "refuse"
	AttachmentReplace = "replace"
)

// AttachmentCandidate is a file offered to a scanner before it is stored:
// its name and type as declared, its size and a reader over its bytes (a
// scanner that talks to an outside service streams it).
type AttachmentCandidate struct {
	Name   string
	Mime   string
	Size   int64
	Reader io.Reader
	Source string
}

// AttachmentVerdict is a scanner's answer: allow, refuse with a reason, or
// replace the bytes with a sanitised copy (a redaction, an SVG scrub, an
// EXIF strip).
type AttachmentVerdict struct {
	Action      string
	Reason      string
	Replacement []byte
}

// AttachmentScanner sees a file before it is stored (docs/2026-12-26-design-
// attachments.md §15.2). It is called once per candidate, takes no context
// carrier, and sets no span attribute that carries content.
type AttachmentScanner interface {
	// Name is what the node's reflection shows of it.
	Name() string
	// Scan answers for one candidate. An error is the scanner's own failure
	// (down, timed out): the upload fails closed unless attachments.scan_fail
	// is open.
	Scan(ctx context.Context, c AttachmentCandidate) (AttachmentVerdict, error)
}

// AllowAllScanner is the scanner that ships: it allows everything and reads
// nothing. A node with no scanner configured runs none; this is the
// implementation the contract suite holds the built-in to.
type AllowAllScanner struct{}

// Name implements AttachmentScanner.
func (AllowAllScanner) Name() string { return "builtin:allow" }

// Scan implements AttachmentScanner.
func (AllowAllScanner) Scan(ctx context.Context, _ AttachmentCandidate) (AttachmentVerdict, error) {
	if err := ctx.Err(); err != nil {
		return AttachmentVerdict{}, Unavailable("the scan was cut short", err)
	}
	return AttachmentVerdict{Action: AttachmentAllow}, nil
}

// ScanAttachment runs scanners in order over a file, each seeing the
// previous one's output, and returns the bytes to store (the same, or a
// scanner's replacement). A refusal is CodeAttachmentRefused; a scanner that
// fails is CodeScannerUnavailable, unless failOpen, when the scanner is
// skipped. A done context is unavailable before any scanner is asked.
func ScanAttachment(ctx context.Context, scanners []AttachmentScanner, failOpen bool, name, mime, source string, data []byte) ([]byte, error) {
	if len(scanners) == 0 {
		return data, nil
	}
	cur := data
	for _, s := range scanners {
		if err := ctx.Err(); err != nil {
			return nil, New(CodeScannerUnavailable, "the scan was cut short").WithCause(err).WithRetryable(true)
		}
		v, err := s.Scan(ctx, AttachmentCandidate{Name: name, Mime: mime, Size: int64(len(cur)), Reader: bytes.NewReader(cur), Source: source})
		if err == nil {
			err = checkVerdict(v)
		}
		if err != nil {
			if failOpen && ctx.Err() == nil {
				continue
			}
			// never the scanner's own words: its error may name what it read
			if HasCode(err, CodeScannerInvalid) {
				return nil, New(CodeScannerInvalid, "scanner "+s.Name()+" gave an answer that is no verdict").WithCause(err)
			}
			return nil, New(CodeScannerUnavailable, "scanner "+s.Name()+" could not scan the file; it is not stored").WithCause(err).WithRetryable(true)
		}
		switch v.Action {
		case AttachmentRefuse:
			return nil, New(CodeAttachmentRefused, v.Reason).WithDetails(FieldDetail("scanner", "refused", s.Name()))
		case AttachmentReplace:
			cur = v.Replacement
		}
	}
	return cur, nil
}

// checkVerdict is an answer that is a verdict: one of the three actions, a
// refusal with a reason, a replacement with bytes.
func checkVerdict(v AttachmentVerdict) error {
	switch v.Action {
	case AttachmentAllow:
	case AttachmentRefuse:
		if strings.TrimSpace(v.Reason) == "" {
			return New(CodeScannerInvalid, "a refusal says why")
		}
	case AttachmentReplace:
		if len(v.Replacement) == 0 {
			return New(CodeScannerInvalid, "a replacement has bytes")
		}
	default:
		return New(CodeScannerInvalid, "a verdict is allow, refuse or replace")
	}
	return nil
}

// What the converter is asked for (AttachmentConvertWant.Kind).
const ConvertToText = "text"

// AttachmentConvertSource is the file a converter is handed: its ref, type
// and name, its length, and a ranged read so it need not buffer a large one.
type AttachmentConvertSource struct {
	Ref       string
	Mime      string
	Name      string
	Bytes     int64
	ReadRange func(ctx context.Context, off, n int64) (ArtifactRange, error)
}

// AttachmentConvertWant is what the model can take: Kind (ConvertToText) and
// MaxBytes, the most the result may total.
type AttachmentConvertWant struct {
	Kind     string
	MaxBytes int64
}

// AttachmentConverter turns a file the model cannot read into parts it can
// (docs/2026-12-26-design-attachments.md §15.3). It is asked once per (ref,
// want) when the message naming the file is consumed and its result is kept
// as a derived blob, so a replay or a fork never runs it again; a converter
// that crashed the node before that step committed is asked again, so it is
// at least once and never twice in history.
type AttachmentConverter interface {
	Name() string
	Convert(ctx context.Context, src AttachmentConvertSource, want AttachmentConvertWant) ([]Part, error)
}

// AttachmentMatch says a converter takes a media type.
type AttachmentMatch func(mime string) bool

// MatchMimes is the match of media type patterns (exact, or a family).
func MatchMimes(patterns ...string) AttachmentMatch {
	return func(mime string) bool { return MimeMatches(patterns, mime) }
}

// AttachmentConverterEntry is one converter and the types it takes.
type AttachmentConverterEntry struct {
	Match     AttachmentMatch
	Converter AttachmentConverter
}

// AttachmentConverters is the chain: the first entry whose match fits wins.
type AttachmentConverters []AttachmentConverterEntry

// For is the converter for a media type, if any.
func (cs AttachmentConverters) For(mime string) (AttachmentConverter, bool) {
	for _, e := range cs {
		if e.Converter != nil && e.Match != nil && e.Match(mime) {
			return e.Converter, true
		}
	}
	return nil, false
}

// Names is each converter's name, in order.
func (cs AttachmentConverters) Names() []string {
	var out []string
	for _, e := range cs {
		if e.Converter != nil {
			out = append(out, e.Converter.Name())
		}
	}
	return out
}

// ConvertedText checks a converter's answer against what was asked and
// returns it as the text of one derived blob: only text parts, at least
// one, none empty, at most want.MaxBytes in all.
func ConvertedText(parts []Part, want AttachmentConvertWant) (string, error) {
	if want.Kind != ConvertToText {
		return "", New(CodeConverterInvalid, "only a conversion to text is asked for")
	}
	if len(parts) == 0 {
		return "", New(CodeConverterInvalid, "the converter answered no parts")
	}
	texts := make([]string, 0, len(parts))
	var total int64
	for _, p := range parts {
		if p.Type != PartInputText {
			return "", New(CodeConverterInvalid, "the converter answered a part that is not text")
		}
		if strings.TrimSpace(p.Text) == "" {
			return "", New(CodeConverterInvalid, "the converter answered an empty part")
		}
		total += int64(len(p.Text))
		texts = append(texts, p.Text)
	}
	if total > want.MaxBytes {
		return "", New(CodeConvertTooLarge, "the conversion is over the bound (attachments.convert_bytes)")
	}
	return strings.Join(texts, "\n\n"), nil
}

// TextInliner is the converter that ships: a file of a text type read as
// UTF-8 text, at most want.MaxBytes of it. No PDF, office, OCR or image
// library ships (docs/2026-12-26-design-attachments.md §14).
type TextInliner struct{}

// Name implements AttachmentConverter.
func (TextInliner) Name() string { return "builtin:text" }

// Convert implements AttachmentConverter.
func (TextInliner) Convert(ctx context.Context, src AttachmentConvertSource, want AttachmentConvertWant) ([]Part, error) {
	if want.Kind != ConvertToText || want.MaxBytes <= 0 {
		return nil, New(CodeConverterInvalid, "the text inliner answers text, within a bound")
	}
	if err := ctx.Err(); err != nil {
		return nil, Unavailable("the conversion was cut short", err)
	}
	r, err := src.ReadRange(ctx, 0, want.MaxBytes+1)
	if err != nil {
		return nil, err
	}
	if int64(len(r.Data)) > want.MaxBytes {
		return nil, New(CodeConvertTooLarge, "the file is over the conversion bound (attachments.convert_bytes)")
	}
	if !utf8.Valid(r.Data) {
		return nil, New(CodeConverterInvalid, "the file is not UTF-8 text")
	}
	return []Part{{Type: PartInputText, Text: string(r.Data)}}, nil
}

// DefaultAttachmentConverters is the chain a node with no converter given
// runs: the text inliner alone, for the text types the loop does not read
// natively.
func DefaultAttachmentConverters() AttachmentConverters {
	return AttachmentConverters{{Match: IsTextLikeMime, Converter: TextInliner{}}}
}

// textLikeTypes are what the text inliner takes: the text types (the loop
// reads most of these itself) and the text formats an operator who widens the
// ceiling list (attachments.types) may add.
var textLikeTypes = []string{
	"text/*", "application/json", "application/x-ndjson", "application/ndjson", "application/x-yaml",
	"application/yaml", "application/toml", "application/javascript", "application/sql", "application/x-sh",
	"application/xml",
}

// IsTextLikeMime says a media type's bytes are text the text inliner takes.
func IsTextLikeMime(mime string) bool {
	return MimeMatches(textLikeTypes, mime) || hasSuffixes(mime, "+json", "+xml")
}

func hasSuffixes(mime string, suffixes ...string) bool {
	mt := NormalMime(mime)
	for _, s := range suffixes {
		if strings.HasSuffix(mt, s) {
			return true
		}
	}
	return false
}

// RunAttachmentConverter asks a converter for the text of one file and
// checks what it answered (ConvertedText). A done context is unavailable
// before the converter is asked.
func RunAttachmentConverter(ctx context.Context, c AttachmentConverter, src AttachmentConvertSource, want AttachmentConvertWant) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", Unavailable("the conversion was cut short", err)
	}
	if want.MaxBytes <= 0 {
		return "", New(CodeConvertTooLarge, "no bytes may be converted (attachments.convert_bytes)")
	}
	parts, err := c.Convert(ctx, src, want)
	if err != nil {
		return "", err
	}
	return ConvertedText(parts, want)
}

// AttachmentFetcher fetches the file a url names, for an attachment a client
// sent by reference (an A2A url part, docs/2026-12-26-design-attachments.md
// §7): https only, through the node's egress guard (every address the name
// resolves to and every redirect's is checked), no credential and no cookie
// sent, the body stopped at maxBytes + 1 mid-stream, a timeout. The node's
// implementation is the root's; a node built without one refuses url parts
// (CodeAttachmentFetchUnavailable). An error is a domain error of one of
// CodeAttachmentURL, CodeAttachmentURLTooLarge or CodeAttachmentFetchUnavailable.
type AttachmentFetcher interface {
	Fetch(ctx context.Context, rawURL string, maxBytes int64) (FetchedAttachment, error)
}

// FetchedAttachment is a fetched file: its bytes, the type the server
// declared (a hint; the sniff decides) and the last element of the final
// url's path, a name when the client gave none.
type FetchedAttachment struct {
	Data []byte
	Mime string
	Name string
}
