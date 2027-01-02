package usecase_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/scannertest"
)

// The upload calls the scanners (docs/2026-12-26-design-attachments.md §15.2):
// before the blob is stored, once per upload, a refusal stores nothing, a
// replacement's bytes are what is stored and referenced, a scanner's failure
// follows attachments.scan_fail.

func (a *attachmentsEnv) scanWith(failOpen bool, scanners ...domain.AttachmentScanner) {
	a.blobs.Scanners = scanners
	a.attach = &domain.AttachmentSettings{}
	if failOpen {
		a.attach.ScanFail = domain.ScanFailOpen
	}
}

// storedAfter is the bytes a session's single blob holds (nil: none).
func (a *attachmentsEnv) storedAfter(t *testing.T) []byte {
	t.Helper()
	list, err := a.arts.List(context.Background(), a.sid)
	require.NoError(t, err)
	if len(list) == 0 {
		return nil
	}
	require.Len(t, list, 1)
	_, data, err := a.arts.Get(context.Background(), a.sid, list[0].Ref)
	require.NoError(t, err)
	return data
}

// the suite, through the node's own upload, on the memory scanner and the
// built-in one
func uploadThrough(t *testing.T) func(context.Context, []domain.AttachmentScanner, bool, []byte) ([]byte, error) {
	return func(_ context.Context, scanners []domain.AttachmentScanner, failOpen bool, data []byte) ([]byte, error) {
		a := newAttachmentsEnv(t)
		a.scanWith(failOpen, scanners...)
		_, err := a.upload(t, "text/plain", data)
		return a.storedAfter(t), err
	}
}

func TestBlobs_MemoryScannerHoldsTheContract(t *testing.T) {
	scannertest.Run(t, func(t *testing.T) scannertest.Harness {
		m := scannertest.NewMemory("memory", func(_ domain.AttachmentCandidate, data []byte) domain.AttachmentVerdict {
			switch string(data) {
			case "virus":
				return domain.AttachmentVerdict{Action: domain.AttachmentRefuse, Reason: "a virus"}
			case "secret 123":
				return domain.AttachmentVerdict{Action: domain.AttachmentReplace, Replacement: []byte("secret ***")}
			}
			return domain.AttachmentVerdict{Action: domain.AttachmentAllow}
		})
		return scannertest.Harness{Scanner: m, Calls: m.Calls, Clean: []byte("hello"), Refused: []byte("virus"),
			Replaced: []byte("secret 123"), Replacement: []byte("secret ***"), Down: m.SetDown, Upload: uploadThrough(t)}
	})
}

func TestBlobs_BuiltInScannerHoldsTheContract(t *testing.T) {
	scannertest.Run(t, func(t *testing.T) scannertest.Harness {
		return scannertest.Harness{Scanner: domain.AllowAllScanner{}, Clean: []byte("hello"), Upload: uploadThrough(t)}
	})
}

// A replaced scanner that refuses an upload stores nothing, and says why.
func TestBlobs_AScannerThatRefusesStoresNothing(t *testing.T) {
	a := newAttachmentsEnv(t)
	s := scannertest.Refusing("dlp", "SSN", "the file holds a social security number")
	a.scanWith(false, s)
	_, err := a.upload(t, "text/plain", []byte("my SSN is 078-05-1120"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAttachmentRefused), "%v", err)
	assert.Equal(t, "req.invalid.attachment_refused", domain.CodeOf(err))
	assert.Contains(t, domain.As(err).Reason, "social security number", "the person is told why")
	assert.Nil(t, a.storedAfter(t), "a refused upload stores nothing")
	assert.Equal(t, 1, s.Calls())
}

// A replacement: the stored blob is the replaced bytes, its ref theirs.
func TestBlobs_AReplacementIsWhatIsStoredAndReferenced(t *testing.T) {
	a := newAttachmentsEnv(t)
	s := scannertest.Replacing("dlp", "078-05-1120", "***-**-****")
	a.scanWith(false, s)
	art, err := a.upload(t, "text/plain", []byte("ssn 078-05-1120 ok"))
	require.NoError(t, err)
	want := []byte("ssn ***-**-**** ok")
	assert.Equal(t, domain.ArtifactRef(want), art.Ref, "the ref is the replaced bytes'")
	assert.EqualValues(t, len(want), art.Bytes)
	_, data, err := a.arts.Get(context.Background(), a.sid, art.Ref)
	require.NoError(t, err)
	assert.Equal(t, want, data)
	assert.Equal(t, want, a.storedAfter(t), "the original is stored nowhere")
	// and the message that names it reads the replacement
	require.NoError(t, a.send(t, "docs", ref(art, "n.txt")))
}

// A replacement is held to what an upload is: its bytes must still be the
// type the upload says, and within the session's total.
func TestBlobs_AReplacementIsCheckedAgain(t *testing.T) {
	a := newAttachmentsEnv(t)
	a.scanWith(false, scannertest.NewMemory("odd", func(domain.AttachmentCandidate, []byte) domain.AttachmentVerdict {
		return domain.AttachmentVerdict{Action: domain.AttachmentReplace, Replacement: tinyPNG}
	}))
	_, err := a.upload(t, "text/plain", []byte("just text"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAttachmentType), "a scanner cannot make a text file a png: %v", err)
	assert.Nil(t, a.storedAfter(t))

	a2 := newAttachmentsEnv(t)
	a2.scanWith(false, scannertest.NewMemory("grow", func(domain.AttachmentCandidate, []byte) domain.AttachmentVerdict {
		return domain.AttachmentVerdict{Action: domain.AttachmentReplace, Replacement: []byte(strings.Repeat("x", 100))}
	}))
	a2.attach.SessionBytes = 50
	_, err = a2.upload(t, "text/plain", []byte("tiny"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeLimitAttachments), "%v", err)
	assert.Nil(t, a2.storedAfter(t))
}

// The scanner is asked once per upload, after the cheap refusals: an upload
// the type check or the session's total refuses is never scanned.
func TestBlobs_ScannedOnceAndAfterTheCheapRefusals(t *testing.T) {
	a := newAttachmentsEnv(t)
	s := scannertest.NewMemory("count", nil)
	a.scanWith(false, s)
	a.mustUpload(t, "text/plain", []byte("one"))
	assert.Equal(t, 1, s.Calls())
	assert.Equal(t, []string{domain.AttachmentFromUpload}, s.Sources())

	_, err := a.upload(t, "image/png", tinyText) // the bytes contradict the type
	require.Error(t, err)
	_, err = a.upload(t, "application/zip", []byte("PK\x03\x04")) // off the ceiling
	require.Error(t, err)
	a.attach.SessionBytes = 5
	_, err = a.upload(t, "text/plain", []byte("too many bytes"))
	require.Error(t, err)
	assert.Equal(t, 1, s.Calls(), "refused before the scanner was asked")
}

// attachments.scan_fail: closed refuses as unavailable (retryable, nothing
// stored); open stores what came, unscanned.
func TestBlobs_AScannerThatFailsFollowsScanFail(t *testing.T) {
	a := newAttachmentsEnv(t)
	s := scannertest.NewMemory("clamav", nil)
	s.SetDown(true)
	a.scanWith(false, s)
	_, err := a.upload(t, "text/plain", []byte("hello"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeScannerUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Nil(t, a.storedAfter(t), "closed: nothing stored")

	a.attach = &domain.AttachmentSettings{ScanFail: domain.ScanFailOpen}
	art := a.mustUpload(t, "text/plain", []byte("hello"))
	assert.Equal(t, domain.ArtifactRef([]byte("hello")), art.Ref, "open: the file is stored as it came")
}

// A node with no scanner scans nothing: the default never fails an upload.
func TestBlobs_NoScannerIsNoScan(t *testing.T) {
	a := newAttachmentsEnv(t)
	art := a.mustUpload(t, "text/plain", []byte("hello"))
	assert.Equal(t, domain.ArtifactRef([]byte("hello")), art.Ref)
}
