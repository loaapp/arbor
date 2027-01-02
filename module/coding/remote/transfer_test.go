package remote_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
	"github.com/loaapp/workspace/engine"
)

// ws_import and ws_export on a workspace on a host (docs/2026-12-26-design-
// attachments.md §8): workspace/1 has no tool that writes or reads bytes (its
// upload and download are in the contract and built by no daemon), so an import
// is the daemon's write of text, bounded by the write's 64 KiB, and an export the
// daemon's read of text, put back together and held to the version the daemon
// names. Anything else is refused, saying so.

func hostWithRoot(t *testing.T) (root string, do func(remote.Request) (engine.Reply, error)) {
	t.Helper()
	d, _ := e2e(t)
	r, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: d.MCPURL(), Token: e2eToken, Clock: memory.NewClock(time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	c := remote.New(viaMCP{r})
	n := 0
	return d.Root(), func(req remote.Request) (engine.Reply, error) {
		n++
		if req.Call.ID == "" {
			req.Call.ID = "t-" + req.Op + "-" + string(rune('a'+n))
		}
		return c.Do(context.Background(), req)
	}
}

func imp(path string, data []byte) remote.Request {
	return remote.Request{Op: remote.OpImport, Args: asJSON(map[string]any{"path": path}), Blob: data}
}

func exp(path string, take *[]byte) remote.Request {
	return remote.Request{Op: remote.OpExport, Args: asJSON(map[string]any{"path": path}), Take: func(b []byte) { *take = b }}
}

// Bytes that go into a host's tree come out of it unchanged: the file is the
// bytes, and the export hands back the same ones, for a file with no final
// newline, with CRLF line endings, with a blank line and with UTF-8.
func TestABlobImportedToAHostComesBackByteForByte(t *testing.T) {
	root, do := hostWithRoot(t)
	for name, data := range map[string][]byte{
		"plain.txt":      []byte("one\ntwo\n\nfour\n"),
		"no-newline.txt": []byte("one\ntwo"),
		"crlf.txt":       []byte("one\r\ntwo\r\n"),
		"utf8.md":        []byte("café – naïve ☃\n"),
		"empty.txt":      nil,
		"one-line.csv":   []byte("a,b,c\n"),
	} {
		r, err := do(imp("in/"+name, data))
		require.NoError(t, err, name)
		assert.Equal(t, "coding.import", r.Fact.Kind, name)
		assert.Equal(t, "in/"+name, body(t, r.Fact)["path"], name)
		got, err := os.ReadFile(filepath.Join(root, "in", name))
		require.NoError(t, err, name)
		assert.Equal(t, data, append([]byte(nil), got...), "%s: the host's file is the bytes", name)

		var out []byte
		r, err = do(exp("in/"+name, &out))
		require.NoError(t, err, name)
		assert.Equal(t, data, append([]byte(nil), out...), "%s: the export is the bytes", name)
		assert.Equal(t, "coding.export", r.Fact.Kind, name)
		assert.Equal(t, fmt.Sprint(len(data)), num(object(t, r.Fact.Body)["bytes"]), name)
	}
}

// What a host's write cannot carry is refused before anything is sent: a file
// larger than the daemon's 64 KiB of text, and bytes that are not text (an
// image), each saying what it is and what workspace/1 lacks.
func TestAnImportToAHostRefusesWhatItsWriteCannotCarry(t *testing.T) {
	root, do := hostWithRoot(t)

	exactly := bytes.Repeat([]byte("x"), remote.WriteBytes-1)
	exactly = append(exactly, '\n')
	_, err := do(imp("big/exact.txt", exactly))
	require.NoError(t, err, "a file of exactly the write's bound goes")
	st, err := os.Stat(filepath.Join(root, "big", "exact.txt"))
	require.NoError(t, err)
	assert.Equal(t, int64(remote.WriteBytes), st.Size())

	_, err = do(imp("big/over.txt", append(exactly, 'y')))
	e := requireCode(t, err, remote.CodeTooLarge, false)
	assert.Contains(t, e.Reason, "65536 bytes")
	assert.Contains(t, e.Reason, "upload", "it names the tool workspace/1 lacks")
	assert.NoFileExists(t, filepath.Join(root, "big", "over.txt"))

	png := append([]byte("\x89PNG\r\n\x1a\n\x00\x00"), bytes.Repeat([]byte{0xff, 0x00}, 20)...)
	_, err = do(imp("img/a.png", png))
	e = requireCode(t, err, remote.CodeBinary, false)
	assert.Contains(t, e.Reason, "not text")
	assert.Contains(t, e.Reason, "upload")
	assert.NoFileExists(t, filepath.Join(root, "img", "a.png"))

	_, err = do(imp("img/bad.txt", []byte{0xff, 0xfe, 'a'}))
	requireCode(t, err, remote.CodeBinary, false)
}

// An import creates: a path that holds a file is refused (the host's own
// refusal), the bytes there are as they were.
func TestAnImportDoesNotOverwrite(t *testing.T) {
	root, do := hostWithRoot(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "keep.txt"), []byte("mine\n"), 0o644))
	_, err := do(imp("keep.txt", []byte("theirs\n")))
	require.Error(t, err)
	got, _ := os.ReadFile(filepath.Join(root, "keep.txt"))
	assert.Equal(t, "mine\n", string(got))
}

// The host's own path rules hold for both: a path with .., an absolute path
// and a symbolic link out of the tree are refused, and nothing lands outside.
func TestTheHostsPathRulesHoldForAnImportAndAnExport(t *testing.T) {
	root, do := hostWithRoot(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("outside\n"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "link")))
	require.NoError(t, os.Symlink(secret, filepath.Join(root, "peek.txt")))

	for _, p := range []string{"../escape.txt", "a/../../escape.txt", filepath.Join(outside, "abs.txt"), "link/planted.txt", "peek.txt"} {
		_, err := do(imp(p, []byte("x\n")))
		require.Error(t, err, "import to %q", p)
	}
	assert.NoFileExists(t, filepath.Join(outside, "escape.txt"))
	assert.NoFileExists(t, filepath.Join(outside, "abs.txt"))
	assert.NoFileExists(t, filepath.Join(outside, "planted.txt"))
	got, _ := os.ReadFile(secret)
	assert.Equal(t, "outside\n", string(got), "the file outside is as it was")

	for _, p := range []string{"../../etc/hosts", secret, "peek.txt", "link/secret.txt"} {
		var out []byte
		_, err := do(exp(p, &out))
		require.Error(t, err, "export of %q", p)
		assert.Empty(t, out, p)
	}
}

// A file the host's read shows as it cannot hold exactly is refused, saying
// why, rather than copied wrong: a binary file, a line it cuts, a file past the
// export's bound; a path that is no file.
func TestAnExportFromAHostIsExactOrRefused(t *testing.T) {
	root, do := hostWithRoot(t)
	var out []byte

	require.NoError(t, os.WriteFile(filepath.Join(root, "bin.dat"), []byte("a\x00b\x00"), 0o644))
	_, err := do(exp("bin.dat", &out))
	e := requireCode(t, err, remote.CodeBinary, false)
	assert.Contains(t, e.Reason, "download", "it names the tool workspace/1 lacks")
	assert.Empty(t, out)

	require.NoError(t, os.WriteFile(filepath.Join(root, "long.txt"), []byte(strings.Repeat("y", 3000)+"\n"), 0o644))
	_, err = do(exp("long.txt", &out))
	e = requireCode(t, err, remote.CodeInexact, false)
	assert.Contains(t, e.Reason, "exactly")
	assert.Empty(t, out)

	require.NoError(t, os.WriteFile(filepath.Join(root, "huge.txt"), bytes.Repeat([]byte("0123456789abcdef\n"), remote.ExportBytes/17+10), 0o644))
	_, err = do(exp("huge.txt", &out))
	requireCode(t, err, remote.CodeTooLarge, false)
	assert.Empty(t, out)

	_, err = do(exp("missing.txt", &out))
	requireCode(t, err, "not_found", false)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "dir"), 0o755))
	_, err = do(exp("dir", &out))
	require.Error(t, err)
}

// A file of several pages of the host's read is put together whole.
func TestAnExportOfALongFileReadsEveryPage(t *testing.T) {
	root, do := hostWithRoot(t)
	var b strings.Builder
	for i := 1; i <= 5400; i++ {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("z", i%7))
		b.WriteString("\n")
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "pages.txt"), []byte(b.String()), 0o644))
	var out []byte
	_, err := do(exp("pages.txt", &out))
	require.NoError(t, err)
	assert.Equal(t, b.String(), string(out))
}
