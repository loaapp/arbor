package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The files of a session travel with an export (docs/2026-12-26-design-
// attachments.md §12, Q8): the archive file a session is archived to holds
// its rows and state documents and leaves its blobs beside it in the
// session's home, but the file an operator downloads, a quality case keeps
// and an import reads (ArchiveFile) carries the files its rows name, so the
// session it makes can read them, and a replay sees the picture the
// customer sent.

// MaxExportBlobBytes is the most bytes of files one export carries (and one
// import accepts): the file is built and read whole, and a session's uploads
// are capped at attachments.session_bytes each but its agents' files are not.
// An export past it is refused (limit.export_blobs) rather than cut, since a
// file without its picture is not the session it names.
const MaxExportBlobBytes = 256 << 20

// CodeLimitExportBlobs refuses an export that would carry more files than
// MaxExportBlobBytes or MaxForkBlobs allow.
const CodeLimitExportBlobs = "limit.export_blobs"

// blobsOf is the files the rows of a (up to its head) and its actors' states
// name, as its session's home holds them, in the order the rows first name
// them: a message's attachment, the text a converter made of it, a stored
// tool result, a file an actor offered. What a row names that the home does
// not hold is left (a ref may be a note of the memory module's, or a file
// the purge of an origin took), a file whose key is gone ("file removed") is
// left and the export goes on, and the platform's own records (the archive
// file, state documents, exchanges) are never carried: the archive has a
// section for the states, and the exchanges are an audit record of a call.
//
// A file sealed under its uploader's own key (the app's uploads.seal_under:
// participant, D6 of docs/2026-12-26-design-content-encryption.md) is left
// out too. Its ref is a digest under that key, which no import of the
// session's scope could name it by again, and the file is the person's to
// have destroyed wherever it was copied: an export, and the quality case it
// may become, would be a copy their erase cannot reach. It is told by its
// ref: not the digest of its bytes under the session's own scope.
func blobsOf(ctx context.Context, arts domain.ArtifactStore, d domain.Digester, a domain.Archive) ([]domain.BlobDoc, error) {
	if arts == nil {
		return nil, nil
	}
	home := a.Session.ID
	sc := NewForkScan()
	for _, e := range a.Entries {
		if e.Pos <= a.Head {
			sc.Row(e)
		}
	}
	states := map[string]json.RawMessage{}
	for _, ag := range a.Actors {
		if len(ag.State) > 0 {
			states[ag.ID] = ag.State
		}
	}
	sc.AddStates(states)
	if len(sc.Refs) > MaxForkBlobs {
		return nil, domain.New(CodeLimitExportBlobs, fmt.Sprintf("session %s names %d blobs: an export carries at most %d", home, len(sc.Refs), MaxForkBlobs))
	}
	var out []domain.BlobDoc
	var total int64
	for _, r := range sc.Refs {
		rec, err := arts.Stat(ctx, home, r.Ref)
		if domain.HasCode(err, "not_found") || domain.ContentUnreadable(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !isAttachmentRecord(rec) {
			continue
		}
		if total += rec.Bytes; total > MaxExportBlobBytes {
			return nil, domain.New(CodeLimitExportBlobs, fmt.Sprintf("session %s's files total more than %d bytes: an export carries at most that much", home, MaxExportBlobBytes))
		}
		_, data, err := arts.Get(ctx, home, r.Ref)
		if domain.HasCode(err, "not_found") || domain.ContentUnreadable(err) {
			total -= rec.Bytes
			continue
		}
		if err != nil {
			return nil, err
		}
		digest, err := d.Digest(ctx, domain.ContentScope(a.Session), data)
		if err != nil {
			return nil, err
		}
		if rec.Ref != "art_"+digest {
			total -= rec.Bytes
			continue // sealed under its uploader's key: not carried
		}
		out = append(out, domain.BlobDoc{Ref: rec.Ref, Mime: rec.Mime, Description: rec.Description, CreatedBy: rec.CreatedBy,
			CreatedAt: rec.CreatedAt, Offered: rec.Offered, Data: data})
	}
	return out, nil
}

// homeHoldsFiles says the session's home holds a blob that is not one of the
// platform's own records: what decides whether an archived session's file,
// read as it is stored, would leave files out of an export.
func homeHoldsFiles(ctx context.Context, arts domain.ArtifactStore, home string) (bool, error) {
	if arts == nil {
		return false, nil
	}
	list, err := arts.List(ctx, home)
	if err != nil {
		return false, err
	}
	for _, a := range list {
		if isAttachmentRecord(a) {
			return true, nil
		}
	}
	return false, nil
}

// restoreBlobs stores the files of the archive an import reads in the new
// session's home, before its row is written as the state documents are: each
// must be the file its ref names (the keyed digest of its bytes under the
// archive's scope, else CodeInvalidArchive), is sealed by the store under the
// scope the import states (so an upload sealed under its uploader's key is
// sealed again under the partition's, and outlives it), and keeps its record
// (type, description, who made it, whether it was offered) beside the ref the
// rows already use. The attachments the archive's messages name that no
// stored file answers for are Missing: the import goes on, the session reads
// them as unavailable, as a replay whose blob is gone does. A file that a
// change of scope would give another ref (an import into another app's
// scope on a node that seals) is not stored: the rows could not name it.
func (u ImportSession) restoreBlobs(ctx context.Context, arc domain.Archive, dest domain.ScopeKey, sessionID string) (stored int, missing []string, err error) {
	wanted := attachmentRefsOf(arc)
	if u.Artifacts == nil || len(arc.Blobs) == 0 {
		return 0, wanted, nil
	}
	from, to := domain.ContentScope(arc.Session), dest
	digester := digesterOf(u.Digester)
	scope := blobScopeOf(u.Artifacts, dest)
	have := map[string]bool{}
	var total int64
	for _, b := range arc.Blobs {
		if total += int64(len(b.Data)); total > MaxExportBlobBytes {
			return 0, nil, domain.New(CodeInvalidArchive, fmt.Sprintf("the archive carries more than %d bytes of files", MaxExportBlobBytes)).
				WithDetails(domain.FieldDetail("file", "blobs", "at most "+fmt.Sprint(MaxExportBlobBytes)+" bytes"))
		}
		digest, err := digester.Digest(ctx, from, b.Data)
		if err != nil {
			return 0, nil, err
		}
		if !strings.HasPrefix(b.Ref, "art_") || b.Ref != "art_"+digest {
			return 0, nil, domain.New(CodeInvalidArchive, "a file of the archive is not the file of its ref").
				WithDetails(domain.FieldDetail("file", "blob", b.Ref))
		}
		if to != from {
			into, err := digester.Digest(ctx, to, b.Data)
			if err != nil {
				return 0, nil, err
			}
			if "art_"+into != b.Ref {
				continue // the rows name it by the ref of another scope: no copy could be read
			}
		}
		by := b.CreatedBy
		if by == "" {
			by = "import"
		}
		art, err := putHome(ctx, u.Artifacts, scope, sessionID, b.Mime, b.Data, by, u.Clock.Now())
		if err != nil {
			return 0, nil, err
		}
		if art.Ref != b.Ref {
			return 0, nil, domain.Internal(fmt.Sprintf("a file of the archive was stored as %s, not %s", art.Ref, b.Ref), nil)
		}
		if b.Description != "" {
			if err := u.Artifacts.SetDescription(ctx, sessionID, art.Ref, b.Description); err != nil {
				return 0, nil, err
			}
		}
		if b.Offered {
			if err := u.Artifacts.Offer(ctx, sessionID, art.Ref); err != nil {
				return 0, nil, err
			}
		}
		if !have[b.Ref] {
			have[b.Ref] = true
			stored++
		}
	}
	for _, ref := range wanted {
		if !have[ref] {
			missing = append(missing, ref)
		}
	}
	return stored, missing, nil
}

// attachmentRefsOf is the refs of the attachments the archive's messages
// name up to its head, each once in the order named: what the person sent,
// the files an import is judged on.
func attachmentRefsOf(arc domain.Archive) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range arc.Entries {
		if e.Pos > arc.Head || e.Entry != "message" {
			continue
		}
		list, err := domain.AttachmentsOf(e.Payload)
		if err != nil {
			continue
		}
		for _, a := range list {
			if !seen[a.Ref] {
				seen[a.Ref] = true
				out = append(out, a.Ref)
			}
		}
	}
	return out
}
