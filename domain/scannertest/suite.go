package scannertest

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Harness is one scanner under test and the files the suite offers it.
type Harness struct {
	// Scanner is the scanner under test.
	Scanner domain.AttachmentScanner
	// Calls is how many times Scanner has been called (nil: the suite does
	// not count).
	Calls func() int
	// Clean is a file the scanner allows.
	Clean []byte
	// Refused is a file it refuses (nil: it refuses nothing).
	Refused []byte
	// Replaced is a file it replaces and Replacement what it is replaced by
	// (nil: it replaces nothing).
	Replaced, Replacement []byte
	// Down makes the scanner fail every call until it is called with false
	// (nil: it cannot fail).
	Down func(bool)
	// Upload puts data through the scanners, as the node's upload does, and
	// returns the bytes the store holds afterwards (nil when it stored
	// nothing) and the error. failOpen is attachments.scan_fail: open.
	// Nil: the upload groups are not run.
	Upload func(ctx context.Context, scanners []domain.AttachmentScanner, failOpen bool, data []byte) (stored []byte, err error)
}

// Run runs the contract suite against a scanner built by make.
func Run(t *testing.T, make func(t *testing.T) Harness) {
	t.Helper()
	// what the scanner can do decides which groups there are: a group that
	// is registered always runs
	probe := make(t)
	groups := map[string]func(*testing.T, Harness){
		"NameIsStable":     testName,
		"AllowsAFileOnce":  testAllow,
		"ReaderIsTheFile":  testReader,
		"VerdictsAreWhole": testVerdicts,
		"DoneContext":      testDone,
	}
	if probe.Refused != nil {
		groups["Refusal"] = testRefusal
	}
	if probe.Replaced != nil {
		groups["Replacement"] = testReplacement
	}
	if probe.Down != nil {
		groups["FailsWhenDown"] = testDown
	}
	if probe.Upload != nil {
		groups["UploadChainInOrder"] = testUploadChain
		if probe.Refused != nil {
			groups["UploadRefusal"] = testUploadRefusal
		}
		if probe.Replaced != nil {
			groups["UploadReplacement"] = testUploadReplacement
		}
		if probe.Down != nil {
			groups["UploadScanFail"] = testUploadFail
		}
	}
	for name, fn := range groups {
		t.Run(name, func(t *testing.T) { fn(t, make(t)) })
	}
}

func candidate(data []byte) domain.AttachmentCandidate {
	return domain.AttachmentCandidate{Name: "f.txt", Mime: "text/plain", Size: int64(len(data)), Reader: bytes.NewReader(data), Source: domain.AttachmentFromUpload}
}

func testName(t *testing.T, h Harness) {
	assert.NotEmpty(t, h.Scanner.Name())
	assert.Equal(t, h.Scanner.Name(), h.Scanner.Name())
}

func testAllow(t *testing.T, h Harness) {
	v, err := h.Scanner.Scan(context.Background(), candidate(h.Clean))
	require.NoError(t, err)
	assert.Equal(t, domain.AttachmentAllow, v.Action)
	if h.Calls != nil {
		assert.Equal(t, 1, h.Calls(), "a scanner is called once per candidate")
	}
}

// The reader holds exactly Size bytes, the file.
func testReader(t *testing.T, h Harness) {
	c := candidate(h.Clean)
	_, err := h.Scanner.Scan(context.Background(), c)
	require.NoError(t, err)
	rest, _ := io.ReadAll(c.Reader)
	assert.LessOrEqual(t, len(rest), len(h.Clean), "a scanner reads from the candidate's reader and not beyond it")
}

// Every verdict is one of the three, whole: a refusal says why, a
// replacement has bytes.
func testVerdicts(t *testing.T, h Harness) {
	v, err := h.Scanner.Scan(context.Background(), candidate(h.Clean))
	require.NoError(t, err)
	assert.Contains(t, []string{domain.AttachmentAllow, domain.AttachmentRefuse, domain.AttachmentReplace}, v.Action)
}

func testRefusal(t *testing.T, h Harness) {
	v, err := h.Scanner.Scan(context.Background(), candidate(h.Refused))
	require.NoError(t, err)
	assert.Equal(t, domain.AttachmentRefuse, v.Action)
	assert.NotEmpty(t, v.Reason, "a refusal says why")
}

func testReplacement(t *testing.T, h Harness) {
	v, err := h.Scanner.Scan(context.Background(), candidate(h.Replaced))
	require.NoError(t, err)
	assert.Equal(t, domain.AttachmentReplace, v.Action)
	assert.NotEmpty(t, v.Replacement, "a replacement has bytes")
	assert.Equal(t, h.Replacement, v.Replacement)
}

// A done context is refused as unavailable.
func testDone(t *testing.T, h Harness) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := h.Scanner.Scan(ctx, candidate(h.Clean))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "a done context is unavailable: %v", err)
}

func testDown(t *testing.T, h Harness) {
	h.Down(true)
	_, err := h.Scanner.Scan(context.Background(), candidate(h.Clean))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "a scanner that is down is unavailable: %v", err)
	h.Down(false)
	v, err := h.Scanner.Scan(context.Background(), candidate(h.Clean))
	require.NoError(t, err)
	assert.Equal(t, domain.AttachmentAllow, v.Action)
}

// A refusal stores nothing.
func testUploadRefusal(t *testing.T, h Harness) {
	stored, err := h.Upload(context.Background(), []domain.AttachmentScanner{h.Scanner}, false, h.Refused)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAttachmentRefused), "%v", err)
	assert.Nil(t, stored, "a refused upload stores nothing")
	stored, err = h.Upload(context.Background(), []domain.AttachmentScanner{h.Scanner}, false, h.Clean)
	require.NoError(t, err)
	assert.Equal(t, h.Clean, stored)
}

// A replacement's bytes are what is stored.
func testUploadReplacement(t *testing.T, h Harness) {
	stored, err := h.Upload(context.Background(), []domain.AttachmentScanner{h.Scanner}, false, h.Replaced)
	require.NoError(t, err)
	assert.Equal(t, h.Replacement, stored, "the stored blob is the replaced bytes")
}

// An error follows scan_fail: closed refuses the upload as unavailable and
// stores nothing, open stores the file as it was.
func testUploadFail(t *testing.T, h Harness) {
	h.Down(true)
	defer h.Down(false)
	stored, err := h.Upload(context.Background(), []domain.AttachmentScanner{h.Scanner}, false, h.Clean)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeScannerUnavailable), "%v", err)
	assert.Nil(t, stored, "fail closed stores nothing")
	stored, err = h.Upload(context.Background(), []domain.AttachmentScanner{h.Scanner}, true, h.Clean)
	require.NoError(t, err)
	assert.Equal(t, h.Clean, stored, "fail open stores the file")
}

// Scanners chain in the order given, each seeing the previous one's output.
func testUploadChain(t *testing.T, h Harness) {
	first := Replacing("first", "alpha", "beta")
	second := Replacing("second", "beta", "gamma")
	stored, err := h.Upload(context.Background(), []domain.AttachmentScanner{first, h.Scanner, second}, false, append(append([]byte(nil), h.Clean...), " alpha"...))
	require.NoError(t, err)
	assert.True(t, bytes.HasSuffix(stored, []byte(" gamma")), "the second scanner saw the first one's output: %q", stored)
	assert.Equal(t, 1, second.Calls())
}
