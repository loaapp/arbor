package usecase

import (
	"context"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// AdoptAttachment makes a file a client sent with a message (an A2A file
// part: its bytes, or a url) a blob of the caller's session, by the same
// checks an upload goes through (Blobs.PutAttachment: the sniff, the ceiling
// list, the session's bytes, the scanners), and answers the reference the
// message names it by. It is the door of docs/2026-12-26-design-
// attachments.md §3 and §7 for every protocol that carries a file inside a
// message: the file is stored before the message is, so a replay never
// reads a url.
//
// A url is fetched only where attachments.fetch_urls is on (else
// domain.CodeAttachmentFetchOff, nothing fetched), by the node's
// domain.AttachmentFetcher (the egress guard), stopped at MaxBytes + 1.
type AdoptAttachment struct {
	Blobs   Blobs
	Fetcher domain.AttachmentFetcher
	// Ceiling is the node's upload ceiling in bytes (MaxArtifactBytes): no
	// file is larger, whatever a root declares.
	Ceiling int64
}

// AdoptAttachmentCmd is one file part: a filename and a declared type (both
// optional: the type is sniffed, the name falls back to the url's) and
// exactly one of the bytes or the url. MaxBytes is what the receiving actor
// accepts at most (0: the node's ceiling).
type AdoptAttachmentCmd struct {
	Name, Mime string
	Raw        []byte
	URL        string
	MaxBytes   int64
}

// Do adopts the file. The caller is resolved against the session the file
// goes to, and holds session.upload there (Blobs.PutAttachment asks).
func (u AdoptAttachment) Do(ctx context.Context, c domain.Caller, cmd AdoptAttachmentCmd) (domain.Attachment, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Attachment{}, err
	}
	limit := cmd.MaxBytes
	if u.Ceiling > 0 && (limit <= 0 || limit > u.Ceiling) {
		limit = u.Ceiling
	}
	data, mime, name, source := cmd.Raw, cmd.Mime, cmd.Name, domain.AttachmentFromA2ARaw
	if cmd.URL != "" {
		source = domain.AttachmentFromURL
		if !c.May(domain.ActionUpload) {
			return domain.Attachment{}, c.Refuse("no session.upload grant on this session")
		}
		if u.Blobs.Settings != nil {
			settings, err := u.Blobs.Settings(ctx, session.App)
			if err != nil {
				return domain.Attachment{}, err
			}
			if !settings.Attachments.FetchURLsOrDefault() {
				return domain.Attachment{}, domain.New(domain.CodeAttachmentFetchOff,
					"this node does not fetch a file by its address: send its bytes (a raw part), or ask the operator to turn on attachments.fetch_urls").
					WithDetails(domain.FieldDetail("url", "fetch_urls_off", "attachments.fetch_urls is off"))
			}
		} else {
			return domain.Attachment{}, domain.New(domain.CodeAttachmentFetchOff, "this node does not fetch a file by its address (attachments.fetch_urls is off)")
		}
		if u.Fetcher == nil {
			return domain.Attachment{}, domain.New(domain.CodeAttachmentFetchUnavailable, "this node has no way to fetch a file by its address").WithRetryable(true)
		}
		got, err := u.Fetcher.Fetch(ctx, cmd.URL, limit)
		if err != nil {
			return domain.Attachment{}, err
		}
		data = got.Data
		if mime == "" {
			mime = got.Mime
		}
		if name == "" {
			name = got.Name
		}
	}
	if int64(len(data)) > limit {
		return domain.Attachment{}, domain.New(domain.CodeAttachments, fmt.Sprintf("the file is %d bytes and at most %d are taken", len(data), limit)).
			WithDetails(domain.FieldDetail("file", domain.DetailMaxBytes, fmt.Sprintf("at most %d bytes", limit)))
	}
	if n := domain.NormalMime(mime); n == "" || n == "application/octet-stream" {
		mime = domain.GuessAttachmentType(data)
	}
	art, err := u.Blobs.PutAttachment(ctx, c, PutAttachmentCmd{Name: domain.CleanAttachmentName(name), Mime: mime, Source: source, Data: data})
	if err != nil {
		return domain.Attachment{}, err
	}
	if name = domain.CleanAttachmentName(name); name == "" {
		name = "attachment"
	}
	return domain.Attachment{Ref: art.Ref, Name: name, Mime: art.Mime}, nil
}
