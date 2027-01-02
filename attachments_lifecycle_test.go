package arbor_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/domain/convertertest"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/usecase"
)

// The life of an attachment's bytes (docs/2026-12-26-design-attachments.md
// §13 A7): a participant's erase deletes what they uploaded, a purge and an
// erase of a partition leave no file, an export carries the files and an
// import stores them, and the residue check names what is left.

const lifecycleApp = "plugdesk"

// lifecycle is a plug with the operator's caller at hand and what a test asks
// of the lifecycle use cases.
type lifecycle struct {
	*plug
	ops arbortest.Caller
	ctx context.Context
}

func bootLifecycle(t *testing.T, opts ...arbor.Option) *lifecycle {
	t.Helper()
	p := bootPlug(t, opts...)
	ops := p.n.Identity("ops", domain.AudienceEmployee)
	return &lifecycle{plug: p, ops: ops, ctx: ops.Context(p.n.Ctx)}
}

func (l *lifecycle) held(sid string) map[string]domain.Artifact {
	l.n.T.Helper()
	arts, err := l.n.App.Stores.Artifacts.List(l.n.Ctx, sid)
	require.NoError(l.n.T, err)
	out := map[string]domain.Artifact{}
	for _, a := range arts {
		out[a.Ref] = a
	}
	return out
}

func (l *lifecycle) residue(cmd usecase.ResidueCmd) usecase.CheckAnswer {
	l.n.T.Helper()
	cmd.App = lifecycleApp
	ans, err := l.n.App.CheckConsistency.DoResidue(l.ctx, cmd)
	require.NoError(l.n.T, err)
	return ans
}

// export is the session's archive file now, decoded.
func (l *lifecycle) export(sid string) ([]byte, domain.Archive) {
	l.n.T.Helper()
	ctx, c, err := arbortest.SessionCaller(l.ctx, l.n.App, sid)
	require.NoError(l.n.T, err)
	_, file, err := l.n.App.ArchiveFile.Do(ctx, c, sid, 0)
	require.NoError(l.n.T, err)
	arc, err := archive.Codec{}.Decode(bytes.NewReader(file))
	require.NoError(l.n.T, err)
	return file, arc
}

func (l *lifecycle) importFile(file []byte) (usecase.ImportSessionResult, error) {
	l.n.T.Helper()
	return l.n.App.ImportSession.Do(l.ctx, usecase.ImportSessionCmd{App: lifecycleApp, File: bytes.NewReader(file), Kind: domain.SessionReplay})
}

// A person's erase deletes the files they made in the sessions they are in,
// leaves what other people and agents made, and leaves the text an agent
// made of their file (sealed under the partition's key, so it outlives the
// file, §10); its answer names the sessions, and the residue check over them
// finds nothing, then names a file of theirs put back.
func TestAParticipantsEraseDeletesTheirFilesAndKeepsWhatAgentsMadeOfThem(t *testing.T) {
	conv := convertertest.NewMemory("vnd2text", func(s string) string { return "TEXT OF " + s })
	l := bootLifecycle(t, arbor.WithAttachmentConverter(domain.MatchMimes("application/vnd.test"), conv))
	art, err := l.upload("application/vnd.test", []byte("sheet body"))
	require.NoError(t, err)
	l.post(art, "sheet.vnd")
	l.answered(1)
	theirs, err := l.n.App.Stores.Artifacts.Put(l.n.Ctx, l.sid, "text/plain", []byte("a bystander's file"), "bystander", arbortest.Start)
	require.NoError(t, err)
	before := l.held(l.sid)
	var derived string
	for ref, a := range before {
		if a.Description == "converted from "+art.Ref {
			derived = ref
		}
	}
	require.NotEmpty(t, derived, "the converter's text is a blob of the session: %v", before)

	svc := domain.WithIdentity(l.n.Ctx, arbortest.Service)
	res, err := l.n.App.EraseParticipant.Do(svc, usecase.EraseParticipantCmd{App: lifecycleApp, Subject: "ops"})
	require.NoError(t, err)
	assert.Equal(t, []string{l.sid}, res.Sessions)
	assert.Equal(t, 1, res.Blobs, "their one upload")
	assert.Equal(t, 1, res.DerivedKept, "the text made of it stays, and the answer says so")

	after := l.held(l.sid)
	assert.NotContains(t, after, art.Ref, "no file of theirs is left")
	for _, a := range after {
		assert.NotEqual(t, "ops", a.CreatedBy, "%s", a.Ref)
	}
	assert.Contains(t, after, theirs.Ref, "another person's file stays")
	assert.Contains(t, after, derived, "the derived text stays (its own erase is the app's)")
	assert.Empty(t, l.residue(usecase.ResidueCmd{Subject: "ops", Sessions: res.Sessions}).Findings)

	// a file of theirs that survived (a failed delete) is named
	_, err = l.n.App.Stores.Artifacts.Put(l.n.Ctx, l.sid, "text/plain", []byte("left behind"), "ops", arbortest.Start)
	require.NoError(t, err)
	got := l.residue(usecase.ResidueCmd{Subject: "ops", Sessions: res.Sessions}).Findings
	require.Len(t, got, 1)
	assert.Equal(t, "residue.participant_blob", got[0].What)
	assert.Equal(t, l.sid, got[0].Session)
	assert.NotEmpty(t, l.residue(usecase.ResidueCmd{Sessions: res.Sessions}).Findings, "asked as a purge's, the live session's row and its files are residue")
}

// A person who left the session before asking to be erased still has their
// files removed: the erase finds the sessions by the participant rows the
// kernel keeps after a leave, not by who is present now.
func TestAParticipantsEraseFindsTheirFilesInASessionTheyLeft(t *testing.T) {
	l := bootLifecycle(t)
	art, err := l.upload("text/plain", []byte("a letter I sent before leaving"))
	require.NoError(t, err)
	l.post(art, "letter.txt")
	l.answered(1)
	ses, err := l.n.App.Stores.Coord.GetSession(l.n.Ctx, l.sid)
	require.NoError(t, err)
	var pid string
	for _, p := range ses.Participants {
		if p.Subject == "ops" {
			pid = p.ID
		}
	}
	require.NotEmpty(t, pid)
	_, err = l.n.App.Stores.Coord.LeaveParticipant(l.n.Ctx, l.sid, pid, l.n.Clock.Now())
	require.NoError(t, err)
	require.Contains(t, l.held(l.sid), art.Ref)

	svc := domain.WithIdentity(l.n.Ctx, arbortest.Service)
	res, err := l.n.App.EraseParticipant.Do(svc, usecase.EraseParticipantCmd{App: lifecycleApp, Subject: "ops"})
	require.NoError(t, err)
	assert.Equal(t, []string{l.sid}, res.Sessions, "the session they left is found")
	assert.Equal(t, 1, res.Blobs)
	assert.NotContains(t, l.held(l.sid), art.Ref)
	assert.Empty(t, l.residue(usecase.ResidueCmd{Subject: "ops", Sessions: res.Sessions}).Findings)
}

// A purge leaves no file, counts the attachments it removed apart from the
// platform's own records, and the residue check over it is clean; a blob
// planted in the emptied home is named.
func TestAPurgeLeavesNoFileAndTheResidueCheckNamesAPlantedOne(t *testing.T) {
	l := bootLifecycle(t)
	art, err := l.upload("text/plain", []byte("a note"))
	require.NoError(t, err)
	l.post(art, "note.txt")
	l.answered(1)
	arbortest.CloseAndWait(t, l.n, l.sid, l.ops)

	ctx, c, err := arbortest.SessionCaller(l.ctx, l.n.App, l.sid)
	require.NoError(t, err)
	res, err := l.n.App.PurgeSession.Do(ctx, c, l.sid)
	require.NoError(t, err)
	assert.True(t, res.Purged)
	assert.Greater(t, res.Blobs, res.Attachments, "the exchanges and state documents are blobs, not attachments")
	assert.Equal(t, 1, res.Attachments)
	assert.Empty(t, l.held(l.sid))
	assert.Empty(t, l.residue(usecase.ResidueCmd{Sessions: []string{l.sid}, Actors: res.Actors}).Findings)

	planted, err := l.n.App.Stores.Artifacts.Put(l.n.Ctx, l.sid, "text/plain", []byte("an orphan no row names"), "someone", arbortest.Start)
	require.NoError(t, err)
	got := l.residue(usecase.ResidueCmd{Sessions: []string{l.sid}, Actors: res.Actors}).Findings
	require.Len(t, got, 1)
	assert.Equal(t, "residue.blob", got[0].What)
	assert.Contains(t, got[0].Detail, planted.Ref, "the finding names the blob")
}

// An archive leaves the files beside its archive file, and says how many.
func TestAnArchiveCountsTheFilesItLeavesInTheHome(t *testing.T) {
	l := bootLifecycle(t)
	art, err := l.upload("text/plain", []byte("a note"))
	require.NoError(t, err)
	l.post(art, "note.txt")
	l.answered(1)
	arbortest.CloseAndWait(t, l.n, l.sid, l.ops)

	res, err := arbortest.ArchiveAs(l.ctx, l.n.App, l.sid)
	require.NoError(t, err)
	assert.True(t, res.Archived)
	assert.Equal(t, 1, res.Attachments)
	assert.Contains(t, l.held(l.sid), art.Ref, "the file stays until the purge")

	// an export of the archived session still carries it
	_, arc := l.export(l.sid)
	require.Len(t, arc.Blobs, 1)
	assert.Equal(t, art.Ref, arc.Blobs[0].Ref)
}

// An export carries the files the session's rows name, with their records and
// bytes; the platform's own records (exchanges, state documents) stay out. An
// import stores them in the new session's home, byte for byte, under the
// same refs, and says how many.
func TestAnExportCarriesTheFilesAndAnImportStoresThem(t *testing.T) {
	conv := convertertest.NewMemory("vnd2text", func(s string) string { return "TEXT OF " + s })
	l := bootLifecycle(t, arbor.WithAttachmentConverter(domain.MatchMimes("application/vnd.test"), conv))
	data := []byte("sheet body \x00\xff binary")
	art, err := l.upload("application/vnd.test", data)
	require.NoError(t, err)
	l.post(art, "sheet.vnd")
	l.answered(1)

	file, arc := l.export(l.sid)
	byRef := map[string]domain.BlobDoc{}
	for _, b := range arc.Blobs {
		byRef[b.Ref] = b
		assert.NotEqual(t, domain.StateMIME, b.Mime)
		assert.NotEqual(t, domain.ExchangeMIME, b.Mime)
	}
	require.Contains(t, byRef, art.Ref, "the attachment the message names")
	assert.Equal(t, data, byRef[art.Ref].Data)
	assert.Equal(t, "ops", byRef[art.Ref].CreatedBy)
	assert.Equal(t, "application/vnd.test", byRef[art.Ref].Mime)
	var derived domain.BlobDoc
	for _, b := range arc.Blobs {
		if b.Description == "converted from "+art.Ref {
			derived = b
		}
	}
	assert.Equal(t, "TEXT OF sheet body \x00\xff binary", string(derived.Data), "the text made of it, which the item names")

	res, err := l.importFile(file)
	require.NoError(t, err)
	assert.Equal(t, len(arc.Blobs), res.Blobs)
	assert.Empty(t, res.Missing)
	for ref, b := range byRef {
		rec, got, err := l.n.App.Stores.Artifacts.Get(l.n.Ctx, res.Session.ID, ref)
		require.NoError(t, err, ref)
		assert.Equal(t, b.Data, got, "byte for byte")
		assert.Equal(t, b.Mime, rec.Mime)
		assert.Equal(t, b.CreatedBy, rec.CreatedBy)
	}
}

// An import whose archive carries no bytes for an attachment its messages name
// (the file the session is archived to holds none, or a file is gone) still
// makes the session, says which are missing, and stores no file; an archive
// whose bytes are not the file their ref names is refused whole.
func TestAnImportWithAFileMissingMakesTheSessionAndNamesIt(t *testing.T) {
	l := bootLifecycle(t)
	art, err := l.upload("text/plain", []byte("a note"))
	require.NoError(t, err)
	l.post(art, "note.txt")
	l.answered(1)
	_, arc := l.export(l.sid)
	require.NotEmpty(t, arc.Blobs)

	bare := arc
	bare.Blobs = nil
	var buf bytes.Buffer
	require.NoError(t, archive.Codec{}.Encode(&buf, bare))
	res, err := l.importFile(buf.Bytes())
	require.NoError(t, err, "a file gone is no refusal")
	assert.Equal(t, []string{art.Ref}, res.Missing)
	assert.Zero(t, res.Blobs)
	_, _, err = l.n.App.Stores.Artifacts.Get(l.n.Ctx, res.Session.ID, art.Ref)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)

	forged := arc
	forged.Blobs = append([]domain.BlobDoc(nil), arc.Blobs...)
	for i := range forged.Blobs {
		forged.Blobs[i].Data = []byte("not the file")
	}
	buf.Reset()
	require.NoError(t, archive.Codec{}.Encode(&buf, forged))
	_, err = l.importFile(buf.Bytes())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, usecase.CodeInvalidArchive), "%v", err)
}

// On a node that seals, an import stores each file through the store, which
// seals it under the key of the scope the import states (the session's
// partition, the app's without one): destroying that key makes the copy
// unreadable while it is sealed nowhere else. A file its uploader asked to
// have sealed under their own key (uploads.seal_under: participant) is not
// carried at all, since a copy in an export, or in the case a quality module
// keeps of it, is one their erase could not reach (D6): the import names it
// missing; an export taken after its key is gone goes on without it.
func TestAnImportSealsItsFilesUnderTheDestinationsKeyAndWithholdsTheUploadersOwn(t *testing.T) {
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	keys := ciphertest.NewFake(clock)
	l := bootLifecycle(t, arbor.WithContentKeySource(keys), arbor.WithCipher(secrets.CipherOver(keys, clock)))
	settings := domain.AppSettings{App: lifecycleApp,
		Roles:       map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}},
		Attachments: &domain.AttachmentSettings{Types: append(domain.DefaultAttachmentTypes(), "application/vnd.test")}}
	l.n.PutSettings(settings)
	shared, err := l.upload("text/plain", []byte("the duke's ledger"))
	require.NoError(t, err)
	l.post(shared, "ledger.txt")
	l.answered(1)
	settings.Uploads = &domain.UploadSettings{SealUnder: domain.UploadSealParticipant}
	l.n.PutSettings(settings)
	own, err := l.upload("text/plain", []byte("my medical letter"))
	require.NoError(t, err)
	require.NotEqual(t, shared.Ref, own.Ref)
	l.post(own, "letter.txt")
	l.answered(2)

	file, arc := l.export(l.sid)
	require.Len(t, arc.Blobs, 1, "the uploader's own is withheld")
	assert.Equal(t, shared.Ref, arc.Blobs[0].Ref)
	assert.Equal(t, "the duke's ledger", string(arc.Blobs[0].Data), "the file in the clear")
	assert.NotContains(t, string(file), "my medical letter")
	res, err := l.importFile(file)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Blobs)
	assert.Equal(t, []string{own.Ref}, res.Missing, "the attachment the messages name and the file does not carry")
	_, data, err := l.n.App.Stores.Artifacts.Get(l.n.Ctx, res.Session.ID, shared.Ref)
	require.NoError(t, err)
	assert.Equal(t, "the duke's ledger", string(data))

	// an export after the uploader's key is gone (a file removed) goes on without it
	require.NoError(t, keys.Destroy(l.n.Ctx, domain.ParticipantScope(lifecycleApp, "ops")))
	_, again := l.export(l.sid)
	require.Len(t, again.Blobs, 1)
	assert.Equal(t, shared.Ref, again.Blobs[0].Ref)

	// sealed under the key of the scope the import states: without it, gone
	require.NoError(t, keys.Destroy(l.n.Ctx, domain.ContentScope(res.Session)))
	_, _, err = l.n.App.Stores.Artifacts.Get(l.n.Ctx, res.Session.ID, shared.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "the copy is sealed under the destination's key: %v", err)
}
