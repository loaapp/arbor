package scannertest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/scannertest"
)

// upload is the node's upload reduced to what the suite needs: the scanners,
// then a store that keeps what it is given.
func upload(stored *[][]byte) func(context.Context, []domain.AttachmentScanner, bool, []byte) ([]byte, error) {
	return func(ctx context.Context, scanners []domain.AttachmentScanner, failOpen bool, data []byte) ([]byte, error) {
		out, err := domain.ScanAttachment(ctx, scanners, failOpen, "f.txt", "text/plain", domain.AttachmentFromUpload, data)
		if err != nil {
			return nil, err
		}
		*stored = append(*stored, out)
		return out, nil
	}
}

func TestMemoryHoldsTheContract(t *testing.T) {
	scannertest.Run(t, func(t *testing.T) scannertest.Harness {
		m := scannertest.NewMemory("memory", func(c domain.AttachmentCandidate, data []byte) domain.AttachmentVerdict {
			switch string(data) {
			case "virus":
				return domain.AttachmentVerdict{Action: domain.AttachmentRefuse, Reason: "a virus"}
			case "secret 123":
				return domain.AttachmentVerdict{Action: domain.AttachmentReplace, Replacement: []byte("secret ***")}
			}
			return domain.AttachmentVerdict{Action: domain.AttachmentAllow}
		})
		var stored [][]byte
		return scannertest.Harness{Scanner: m, Calls: m.Calls, Clean: []byte("hello"),
			Refused: []byte("virus"), Replaced: []byte("secret 123"), Replacement: []byte("secret ***"),
			Down: m.SetDown, Upload: upload(&stored)}
	})
}

func TestTheBuiltInScannerHoldsTheContract(t *testing.T) {
	scannertest.Run(t, func(t *testing.T) scannertest.Harness {
		var stored [][]byte
		return scannertest.Harness{Scanner: domain.AllowAllScanner{}, Clean: []byte("hello"), Upload: upload(&stored)}
	})
}

// A chain applies in order and each scanner sees the previous one's output.
func TestScannersChainInOrder(t *testing.T) {
	a := scannertest.Replacing("a", "one", "two")
	b := scannertest.Replacing("b", "two", "three")
	out, err := domain.ScanAttachment(context.Background(), []domain.AttachmentScanner{a, b}, false, "f.txt", "text/plain", domain.AttachmentFromUpload, []byte("one"))
	require.NoError(t, err)
	assert.Equal(t, "three", string(out))
	assert.Equal(t, [][]byte{[]byte("one")}, a.Seen())
	assert.Equal(t, [][]byte{[]byte("two")}, b.Seen())

	// the other way round, b sees the original and changes nothing
	a, b = scannertest.Replacing("a", "one", "two"), scannertest.Replacing("b", "two", "three")
	out, err = domain.ScanAttachment(context.Background(), []domain.AttachmentScanner{b, a}, false, "f.txt", "text/plain", domain.AttachmentFromUpload, []byte("one"))
	require.NoError(t, err)
	assert.Equal(t, "two", string(out))
}

// A refusal stops the chain: the scanners after it are never asked.
func TestARefusalStopsTheChain(t *testing.T) {
	r := scannertest.Refusing("r", "bad", "it is bad")
	after := scannertest.NewMemory("after", nil)
	_, err := domain.ScanAttachment(context.Background(), []domain.AttachmentScanner{r, after}, false, "f.txt", "text/plain", domain.AttachmentFromUpload, []byte("bad file"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAttachmentRefused))
	assert.Contains(t, err.Error(), "it is bad")
	assert.Zero(t, after.Calls())
	assert.Equal(t, "req.invalid.attachment_refused", domain.CodeOf(err))
}

// A scanner that fails: closed is unavailable; open skips that scanner and
// the chain goes on.
func TestAFailingScannerFollowsFailOpen(t *testing.T) {
	down := scannertest.NewMemory("down", nil)
	down.SetDown(true)
	after := scannertest.Replacing("after", "x", "y")
	_, err := domain.ScanAttachment(context.Background(), []domain.AttachmentScanner{down, after}, false, "f", "text/plain", domain.AttachmentFromUpload, []byte("x"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeScannerUnavailable))
	assert.True(t, domain.IsRetryable(err))
	assert.Zero(t, after.Calls())

	out, err := domain.ScanAttachment(context.Background(), []domain.AttachmentScanner{down, after}, true, "f", "text/plain", domain.AttachmentFromUpload, []byte("x"))
	require.NoError(t, err)
	assert.Equal(t, "y", string(out), "open: the failed scanner is skipped, the next one still scans")
}

// An answer that is no verdict is the scanner's fault, not the file's.
func TestAnInvalidVerdictIsInternal(t *testing.T) {
	for name, v := range map[string]domain.AttachmentVerdict{
		"unknown action":        {Action: "shrug"},
		"replace with no bytes": {Action: domain.AttachmentReplace},
		"refuse with no reason": {Action: domain.AttachmentRefuse},
	} {
		t.Run(name, func(t *testing.T) {
			s := scannertest.NewMemory("odd", func(domain.AttachmentCandidate, []byte) domain.AttachmentVerdict { return v })
			_, err := domain.ScanAttachment(context.Background(), []domain.AttachmentScanner{s}, false, "f", "text/plain", domain.AttachmentFromUpload, []byte("x"))
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeScannerInvalid), "%v", err)
			// failing open skips a scanner whose answer is no verdict, as one that failed
			_, err = domain.ScanAttachment(context.Background(), []domain.AttachmentScanner{s}, true, "f", "text/plain", domain.AttachmentFromUpload, []byte("x"))
			require.NoError(t, err, "fail open skips a scanner that failed, whatever the way")
		})
	}
}

// The candidate carries what the scanner is told of the file.
func TestTheCandidateIsWhatTheUploadSays(t *testing.T) {
	var got domain.AttachmentCandidate
	s := scannertest.NewMemory("look", func(c domain.AttachmentCandidate, _ []byte) domain.AttachmentVerdict {
		got = c
		return domain.AttachmentVerdict{Action: domain.AttachmentAllow}
	})
	_, err := domain.ScanAttachment(context.Background(), []domain.AttachmentScanner{s}, false, "q3.csv", "text/csv", domain.AttachmentFromURL, []byte("a,b"))
	require.NoError(t, err)
	assert.Equal(t, "q3.csv", got.Name)
	assert.Equal(t, "text/csv", got.Mime)
	assert.EqualValues(t, 3, got.Size)
	assert.Equal(t, domain.AttachmentFromURL, got.Source)
}

// No scanner is no scan: the bytes come back as they went in.
func TestNoScannersLeaveTheBytesAlone(t *testing.T) {
	out, err := domain.ScanAttachment(context.Background(), nil, false, "f", "text/plain", domain.AttachmentFromUpload, []byte("x"))
	require.NoError(t, err)
	assert.Equal(t, "x", string(out))
}

// A done context is refused as unavailable before any scanner is asked.
func TestADoneContextIsNotScanned(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := scannertest.NewMemory("m", nil)
	_, err := domain.ScanAttachment(ctx, []domain.AttachmentScanner{m}, true, "f", "text/plain", domain.AttachmentFromUpload, []byte("x"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"))
	assert.Zero(t, m.Calls())
}
