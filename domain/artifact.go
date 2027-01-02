package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// Artifact is a blob stored once per session and referenced by Ref from
// transcript placeholders, messages, and outbox events. Bytes never enter
// Postgres, Redis, or telemetry.
type Artifact struct {
	Ref         string // "art_" + sha256 hex of the bytes
	SessionID   string
	Mime        string
	Bytes       int64
	Description string // cached model-generated description (vision resolver)
	CreatedBy   string // agent id or client subject
	CreatedAt   time.Time
	// Offered is an actor's offer of the blob to the session's participants
	// (ArtifactStore.Offer, docs/2026-12-26-design-attachments.md §8): the
	// one way a participant reads what an agent made (Caller.ReadsBlob). A
	// flag on the blob's own record, never on a step; a copy (a fork's)
	// carries it, and it is never cleared.
	Offered bool
}

// ArtifactRef computes the content-addressed ref for data.
func ArtifactRef(data []byte) string {
	sum := sha256.Sum256(data)
	return "art_" + hex.EncodeToString(sum[:])
}

// ArtifactStore is the third and last abstraction: blob storage with a
// different lifecycle from the coordinator and the ephemeral edge. Artifacts
// belong to a session and are deleted with it. Same bytes in the same session
// dedupe to one artifact; sessions never share. Where a method takes a
// sessionID it takes a home as well: the artifacts module keeps a named
// artifact shared across a partition or the app under a home of its own
// (artifacts.Home), which no session id can be and no session's deletion
// touches; DeleteSession on that home is its delete path.
type ArtifactStore interface {
	// Put stores data and returns the artifact. Re-putting identical bytes in
	// the same session returns the existing artifact unchanged.
	Put(ctx context.Context, sessionID, mime string, data []byte, createdBy string, now time.Time) (Artifact, error)
	Get(ctx context.Context, sessionID, ref string) (Artifact, []byte, error)
	Stat(ctx context.Context, sessionID, ref string) (Artifact, error)
	SetDescription(ctx context.Context, sessionID, ref, description string) error
	List(ctx context.Context, sessionID string) ([]Artifact, error)
	// Delete removes one artifact of a session (an archive file no session
	// row points to); deleted is false, with no error, when there is none.
	Delete(ctx context.Context, sessionID, ref string) (deleted bool, err error)
	// Copy copies one artifact, bytes and record (mime, description,
	// creator, creation time), from one home to another under the same ref,
	// inside the store (no bytes pass through the caller, and nothing is read
	// first: an S3 store makes two requests). Idempotent: the ref is content
	// addressed, so copying one the destination holds leaves the destination
	// the source's copy. A source that holds none is not_found.artifact; a
	// failure leaves no artifact under the destination (the record is written
	// last, as a Put's is); a done context is refused as unavailable. A fork
	// copies the documents its steps name with it, so it owns them past its
	// origin's purge.
	Copy(ctx context.Context, fromSessionID, toSessionID, ref string) error
	// DeleteSession removes every artifact of a session and returns how many.
	DeleteSession(ctx context.Context, sessionID string) (int, error)
	// PutNamed stores data as the artifact a describes, under the ref a
	// names: the caller computed the ref, which the store cannot (the
	// sealing decorator stores a blob's sealed bytes under its plaintext's
	// ref, and a.Bytes is the plaintext's length). The record is a's
	// (home, ref, mime, bytes, description, creator, time); a.Bytes of 0
	// is len(data). Idempotent as Put is: a ref the home holds returns the
	// existing artifact unchanged, and the data is not compared. The
	// record is written last. Put is PutNamed with ArtifactRef(data).
	PutNamed(ctx context.Context, a Artifact, data []byte) (Artifact, error)
	// Offer marks one artifact of a home as offered to the session's
	// participants (Artifact.Offered): the actor that made a file says the
	// people of the session may download it (Caller.ReadsBlob admits an
	// offered blob to whoever may read the session). Nothing else of the
	// record changes and no byte is read or written. Idempotent: a blob
	// already offered is left as it is, and nothing un-offers one. A home
	// that holds no such artifact is not_found.artifact (and no record is
	// made for it), a home or a ref that is empty req.invalid.params, a
	// failure unavailable with the blob as unoffered as it was, and a done
	// context is refused as unavailable. A Copy carries the flag with the
	// record.
	Offer(ctx context.Context, sessionID, ref string) error
	// GetRange reads n bytes of an artifact's bytes from off (a ranged
	// read, so a converter or the chunked cipher need not buffer a
	// 15 MiB file): fewer where the artifact ends first, none at or past
	// its end (no error). A negative off or n is req.invalid.params, a
	// missing artifact not_found.artifact. Total is the artifact's whole
	// length in the store.
	GetRange(ctx context.Context, sessionID, ref string, off, n int64) (ArtifactRange, error)
}

// ArtifactRange is a ranged read: the record, the bytes of the range and
// the whole artifact's length.
type ArtifactRange struct {
	Artifact Artifact
	Data     []byte
	Total    int64
}

// ArtifactSealer is an ArtifactStore that seals what it holds, and so can
// be told the scope to seal one blob under: an upload under its uploader's
// participant key (the app's uploads.seal_under setting, D6 of
// docs/2026-12-26-design-content-encryption.md). A store that is not one
// seals nothing and has no scope to state.
type ArtifactSealer interface {
	ArtifactStore
	// PutUnder is Put sealed under scope, which must be the home's own or
	// a participant scope of the home's app; otherwise it is refused
	// (internal.content_scope).
	PutUnder(ctx context.Context, scope ScopeKey, sessionID, mime string, data []byte, createdBy string, now time.Time) (Artifact, error)
	// PutIn is Put into the home of a session whose row is not written
	// yet (a fork's and an import's own documents are put before its rows,
	// so a failure leaves no session): the caller states the scope the row
	// will carry, which a sealing store cannot read from a row that is not
	// there. A row that is there decides: a stated scope that is not its
	// own is refused (conflict.content_scope), as every content write's
	// is (D4); a home that is no session's is placed as ever.
	PutIn(ctx context.Context, scope ScopeKey, sessionID, mime string, data []byte, createdBy string, now time.Time) (Artifact, error)
	// CopyIn is Copy into such a home.
	CopyIn(ctx context.Context, scope ScopeKey, fromSessionID, toSessionID, ref string) error
}

// ValidateArtifactNamed is the semantic validation of a PutNamed, shared by
// every implementation.
func ValidateArtifactNamed(a Artifact, data []byte) error {
	var details []Detail
	if err := ValidateArtifactPut(a.SessionID, a.Mime, data); err != nil {
		if de := As(err); de != nil {
			details = append(details, de.Details...)
		}
	}
	if !strings.HasPrefix(a.Ref, "art_") || len(a.Ref) == 4 {
		details = append(details, FieldDetail("ref", "format", "a ref is art_ and a digest"))
	}
	if a.Bytes < 0 {
		details = append(details, FieldDetail("bytes", "range", "a length is not negative"))
	}
	if len(details) > 0 {
		return Invalid("invalid artifact", details...)
	}
	return nil
}

// ValidateArtifactOffer is the semantic validation of an Offer's home and
// ref, shared by every implementation.
func ValidateArtifactOffer(home, ref string) error {
	var details []Detail
	if home == "" {
		details = append(details, FieldDetail("session_id", "required", "the home is required"))
	}
	if ref == "" {
		details = append(details, FieldDetail("ref", "required", "the ref is required"))
	}
	if len(details) > 0 {
		return Invalid("invalid artifact offer", details...)
	}
	return nil
}

// ValidateArtifactRange is the semantic validation of a GetRange's bounds.
func ValidateArtifactRange(off, n int64) error {
	var details []Detail
	if off < 0 {
		details = append(details, FieldDetail("off", "range", "an offset is not negative"))
	}
	if n < 0 {
		details = append(details, FieldDetail("n", "range", "a length is not negative"))
	}
	if len(details) > 0 {
		return Invalid("invalid artifact range", details...)
	}
	return nil
}

// SliceRange is the bytes of data from off, at most n: what a store whose
// object is in hand answers a GetRange with (none at or past the end).
func SliceRange(data []byte, off, n int64) []byte {
	if off >= int64(len(data)) {
		return nil
	}
	end := off + n
	if end > int64(len(data)) || end < off {
		end = int64(len(data))
	}
	return append([]byte(nil), data[off:end]...)
}

// ValidateArtifactCopy is the semantic validation of a Copy's homes, shared
// by every implementation.
func ValidateArtifactCopy(from, to string) error {
	var details []Detail
	if from == "" {
		details = append(details, FieldDetail("from", "required", "the source home is required"))
	}
	if to == "" {
		details = append(details, FieldDetail("to", "required", "the destination home is required"))
	}
	if len(details) > 0 {
		return Invalid("invalid artifact copy", details...)
	}
	return nil
}

// ValidateArtifactPut is the semantic validation shared by every
// implementation; the edge only checks shape.
func ValidateArtifactPut(sessionID, mime string, data []byte) error {
	var details []Detail
	if sessionID == "" {
		details = append(details, FieldDetail("session_id", "required", "session id is required"))
	}
	if mime == "" {
		details = append(details, FieldDetail("mime", "required", "mime type is required"))
	}
	if len(data) == 0 {
		details = append(details, FieldDetail("data", "required", "artifact is empty"))
	}
	if len(details) > 0 {
		return Invalid("invalid artifact", details...)
	}
	return nil
}

// ArtifactRewriter is an ArtifactStore that can replace the bytes of an
// artifact it holds, keeping its ref and its record: what a sealing store's
// recrypt needs to seal a blob again under a new key version without moving
// its name (docs/2026-12-26-design-content-encryption.md wave C10). The three
// stores the node runs on are; a store that is not cannot be recrypted.
type ArtifactRewriter interface {
	// Rewrite replaces the bytes stored under (home, ref); the record's
	// Bytes, mime, description, creator and time are kept. An artifact the
	// home does not hold is not_found.artifact. Atomic: a reader sees the old
	// bytes or the new, never a mix.
	Rewrite(ctx context.Context, home, ref string, data []byte) error
}
