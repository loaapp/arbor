package usecase

import (
	"context"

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
	// Settings reads an app's live configuration, for uploads.seal_under;
	// nil: the partition's key seals every upload.
	Settings func(ctx context.Context, app string) (domain.AppSettings, error)
}

// Put stores data as a blob of the caller's session, by the caller's
// subject.
func (u Blobs) Put(ctx context.Context, c domain.Caller, mime string, data []byte) (domain.Artifact, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Artifact{}, err
	}
	if !c.May(domain.ActionUpload) {
		return domain.Artifact{}, c.Refuse("no session.upload grant on this session")
	}
	// a store that seals content takes the key an upload is sealed under:
	// the partition's, as all of the session's content, unless the app's
	// uploads.seal_under says the uploader's own (docs/2026-12-26-design-
	// content-encryption.md §11, D6); a store that seals nothing has none
	if sealer, ok := u.Artifacts.(domain.ArtifactSealer); ok && u.Settings != nil && c.Identity.Subject != "" {
		settings, err := u.Settings(ctx, session.App)
		if err != nil {
			return domain.Artifact{}, err
		}
		if settings.Uploads.SealUnderOrDefault() == domain.UploadSealParticipant {
			return sealer.PutUnder(ctx, domain.ParticipantScope(session.App, c.Identity.Subject), session.ID, mime, data, c.Identity.Subject, u.Clock.Now())
		}
	}
	return u.Artifacts.Put(ctx, session.ID, mime, data, c.Identity.Subject, u.Clock.Now())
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
