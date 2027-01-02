package usecase

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Blobs is a session's stored blobs as a client puts and reads them (POST
// and GET /v1/apps/{app}/sessions/{id}/artifacts): content-addressed bytes in the
// artifact store. A caller granted session.upload (a role's may; an
// operator or a service always) puts one; a caller reads one as
// domain.Caller.ReadsBlob says (a participant reads what clients uploaded, never
// an agent's or the platform's blobs: model.md §4 "What a participant
// reads").
type Blobs struct {
	Artifacts domain.ArtifactStore
	Clock     domain.Clock
	// Settings reads an app's live configuration, for uploads.seal_under
	// (nil: the partition's key seals every upload) and the attachments
	// section (nil: the default ceiling list and session total).
	Settings func(ctx context.Context, app string) (domain.AppSettings, error)
	// Scanners see an upload, in order, before it is stored
	// (domain.AttachmentScanner, arbor.WithAttachmentScanner); none: nothing
	// scans.
	Scanners []domain.AttachmentScanner
}

// Put stores data as a blob of the caller's session, by the caller's
// subject. The type it declares must be one the node takes (the ceiling
// list, attachments.types: SVG and HTML are off it) and must not contradict
// the bytes (domain.SniffAttachment), both req.invalid.attachment_type; the
// session's uploads total at most attachments.session_bytes, the upload
// past it limit.attachments. A refused upload stores nothing.
func (u Blobs) Put(ctx context.Context, c domain.Caller, mime string, data []byte) (domain.Artifact, error) {
	return u.PutAttachment(ctx, c, PutAttachmentCmd{Mime: mime, Data: data, Source: domain.AttachmentFromUpload})
}

// PutAttachmentCmd is a file put as an attachment: where it came from
// (domain.AttachmentFromUpload, AttachmentFromA2ARaw, AttachmentFromURL),
// the name the client gave it (only a scanner reads it; the blob keeps none)
// and the type it declares.
type PutAttachmentCmd struct {
	Name, Mime, Source string
	Data               []byte
}

// PutAttachment is Put for a file that came by another way than the upload
// route (an A2A file part, a fetched url): the same checks in the same order,
// the scanners told the source and the name.
func (u Blobs) PutAttachment(ctx context.Context, c domain.Caller, cmd PutAttachmentCmd) (domain.Artifact, error) {
	mime, data := cmd.Mime, cmd.Data
	session, err := callerSession(c)
	if err != nil {
		return domain.Artifact{}, err
	}
	if !c.May(domain.ActionUpload) {
		return domain.Artifact{}, c.Refuse("no session.upload grant on this session")
	}
	var settings domain.AppSettings
	if u.Settings != nil {
		if settings, err = u.Settings(ctx, session.App); err != nil {
			return domain.Artifact{}, err
		}
	}
	mime, err = domain.SniffAttachment(mime, data)
	if err != nil {
		return domain.Artifact{}, err
	}
	if ceiling := settings.Attachments.TypesOrDefault(); !domain.MimeMatches(ceiling, mime) {
		return domain.Artifact{}, domain.New(domain.CodeAttachmentType, fmt.Sprintf("this node does not take %s uploads: it takes %s", mime, strings.Join(ceiling, ", "))).
			WithDetails(domain.FieldDetail("content_type", domain.DetailCeiling, "the node's attachments.types leaves "+mime+" out"))
	}
	if err := u.checkSessionBytes(ctx, c, session, settings.Attachments, data); err != nil {
		return domain.Artifact{}, err
	}
	// the scanners see what passed the cheap checks, once, before anything
	// is stored (an upload carries no filename: the route takes the bytes and
	// the type); what they return is what is stored, held to what an upload
	// is again
	if len(u.Scanners) > 0 {
		scanned, err := domain.ScanAttachment(ctx, u.Scanners, settings.Attachments.ScanFailOrDefault() == domain.ScanFailOpen, cmd.Name, mime, cmd.Source, data)
		if err != nil {
			return domain.Artifact{}, err
		}
		if !bytes.Equal(scanned, data) {
			data = scanned
			if mime, err = domain.SniffAttachment(mime, data); err != nil {
				return domain.Artifact{}, err
			}
			if err := u.checkSessionBytes(ctx, c, session, settings.Attachments, data); err != nil {
				return domain.Artifact{}, err
			}
		}
	}
	// a store that seals content takes the key an upload is sealed under:
	// the partition's, as all of the session's content, unless the app's
	// uploads.seal_under says the uploader's own (docs/2026-12-26-design-
	// content-encryption.md §11, D6); a store that seals nothing has none
	if sealer, ok := u.Artifacts.(domain.ArtifactSealer); ok && u.Settings != nil && c.Identity.Subject != "" {
		if settings.Uploads.SealUnderOrDefault() == domain.UploadSealParticipant {
			return sealer.PutUnder(ctx, domain.ParticipantScope(session.App, c.Identity.Subject), session.ID, mime, data, c.Identity.Subject, u.Clock.Now())
		}
	}
	return u.Artifacts.Put(ctx, session.ID, mime, data, c.Identity.Subject, u.Clock.Now())
}

// checkSessionBytes refuses an upload that would take what the session's
// clients uploaded past attachments.session_bytes. What counts is what
// people put there: the blobs a participant of the session or the caller
// created, never an agent's or the platform's (a model exchange, a
// remembered result). Bytes the session already holds (the same content
// again) add nothing.
func (u Blobs) checkSessionBytes(ctx context.Context, c domain.Caller, session domain.Session, cfg *domain.AttachmentSettings, data []byte) error {
	limit := cfg.SessionBytesOrDefault()
	if _, err := u.Artifacts.Stat(ctx, session.ID, domain.ArtifactRef(data)); err == nil {
		return nil
	}
	held, err := u.Artifacts.List(ctx, session.ID)
	if err != nil {
		return err
	}
	people := map[string]bool{c.Identity.Subject: true}
	for _, p := range session.Participants {
		people[p.Subject] = true
	}
	var total int64
	for _, a := range held {
		if people[a.CreatedBy] && a.Mime != domain.ExchangeMIME {
			total += a.Bytes
		}
	}
	if total+int64(len(data)) > limit {
		return domain.New(domain.CodeLimitAttachments, fmt.Sprintf("this session's uploads total %d bytes and hold at most %d (attachments.session_bytes): %d more would pass it", total, limit, len(data))).
			WithDetails(domain.FieldDetail("body", "session_bytes", fmt.Sprintf("at most %d bytes of uploads a session", limit)))
	}
	return nil
}

// Get reads the caller's session's blob ref.
func (u Blobs) Get(ctx context.Context, c domain.Caller, ref string) (domain.Artifact, []byte, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	if !c.May(domain.ActionRead) {
		return domain.Artifact{}, nil, c.Refuse("no grant to read this session")
	}
	art, data, err := u.Artifacts.Get(ctx, session.ID, ref)
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	if !c.ReadsBlob(art) {
		return domain.Artifact{}, nil, c.Refuse("this artifact is an operator's read (sessions:read_all)")
	}
	return art, data, nil
}
