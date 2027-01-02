package coding_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine/sandbox"
)

// ws_import and ws_export on a workspace of this node (docs/2026-12-26-design-
// attachments.md §8): a session blob goes to a path of the tree, a file of the
// tree becomes a blob of the session, each under the engine's path rules.

// pngBytes is a picture's bytes, with the NULs and the high bytes of a real one.
var pngBytes = append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{0x00, 0xff, 0x0a, 0x0d}, 64)...)

type transferFixture struct {
	*shellFixture
	blobs *memory.ArtifactStore
	n     atomic.Int64
}

func newTransferFixture(t *testing.T, actor string) *transferFixture {
	t.Helper()
	f := newShellFixture(t, nil, hosts{})
	blobs := memory.NewArtifactStore()
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Sandbox: f.m.Sandboxes(), Proxy: f.px, Runtime: shortTemp(t), PATH: "/usr/bin:/bin", Blobs: blobs, Actors: &actors{}})
	require.NoError(t, err)
	f.m = m
	openShell(t, f, actor, sandbox.None)
	return &transferFixture{shellFixture: f, blobs: blobs}
}

// do is one operation, each call its own id as every recorded call has.
func (f *transferFixture) do(t *testing.T, actor, op string, args any) reply {
	t.Helper()
	ws := module.ActorScope{Session: f.ref, Actor: actor, Definition: coding.Definition, Kind: domain.DefinitionActor}
	raw, _ := json.Marshal(args)
	out, err := f.m.For(ws, nil).Methods()[op](context.Background(), module.CallInfo{CallID: fmt.Sprintf("t%d", f.n.Add(1)), Session: f.ref, Actor: actor}, raw)
	require.NoError(t, err, op)
	var r reply
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	return r
}

func (f *transferFixture) blob(t *testing.T, mime string, data []byte) domain.Artifact {
	t.Helper()
	art, err := f.blobs.Put(context.Background(), f.ref.ID, mime, data, "person", f.clock.Now())
	require.NoError(t, err)
	return art
}

func (f *transferFixture) tree(t *testing.T, actor string) string {
	t.Helper()
	w, err := f.store.Get(context.Background(), actor)
	require.NoError(t, err)
	return w.Clone
}

func (r reply) field(t *testing.T, key string) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(r.Result[key], &s); err != nil {
		return string(r.Result[key])
	}
	return s
}

// A blob goes into the tree byte for byte, and the file comes back out as the
// same blob: the round trip's bytes are equal, and so is its reference.
func TestABlobIsImportedAndExportedBackByteForByte(t *testing.T) {
	f := newTransferFixture(t, "p.t1")
	art := f.blob(t, "image/png", pngBytes)

	r := f.do(t, "p.t1", "import", map[string]any{"ref": art.Ref, "path": "design/target.png"})
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Equal(t, "design/target.png", r.field(t, "path"))
	assert.Equal(t, art.Ref, r.field(t, "ref"))
	assert.Equal(t, "image/png", r.field(t, "mime"))
	assert.Equal(t, fmt.Sprint(len(pngBytes)), r.field(t, "bytes"))
	assert.Contains(t, r.text(t), "design/target.png")
	require.NotNil(t, r.Fact)
	assert.Equal(t, "coding.import", r.Fact.Kind)
	assert.NotContains(t, string(r.Result["text"]), "PNG", "no bytes in the reply")
	require.NotNil(t, r.State.Dirty)
	assert.True(t, *r.State.Dirty)
	got, err := os.ReadFile(filepath.Join(f.tree(t, "p.t1"), "design", "target.png"))
	require.NoError(t, err)
	assert.Equal(t, pngBytes, got, "the tree holds the blob's bytes")

	// a file made in the tree by anything else is exported as it is, and the
	// bytes that went in are the bytes that come out, the same content-addressed blob
	ex := f.do(t, "p.t1", "export", map[string]any{"path": "design/target.png"})
	require.Nil(t, ex.Error, "%+v", ex.Error)
	assert.Equal(t, art.Ref, ex.field(t, "ref"), "the same bytes, the same reference")
	assert.Equal(t, "image/png", ex.field(t, "mime"))
	assert.Equal(t, "target.png", ex.field(t, "name"))
	assert.Equal(t, "coding.export", ex.Fact.Kind)
	_, back, err := f.blobs.Get(context.Background(), f.ref.ID, ex.field(t, "ref"))
	require.NoError(t, err)
	assert.Equal(t, pngBytes, back)

	// a file the workspace made is a new blob of the session
	require.NoError(t, os.WriteFile(filepath.Join(f.tree(t, "p.t1"), "report.csv"), []byte("a,b\n1,2\n"), 0o644))
	ex = f.do(t, "p.t1", "export", map[string]any{"path": "report.csv", "name": "Q3 report.csv"})
	require.Nil(t, ex.Error, "%+v", ex.Error)
	assert.Equal(t, "Q3 report.csv", ex.field(t, "name"))
	assert.Equal(t, "text/csv", ex.field(t, "mime"))
	art2, err := f.blobs.Stat(context.Background(), f.ref.ID, ex.field(t, "ref"))
	require.NoError(t, err)
	assert.Equal(t, int64(8), art2.Bytes)
}

// The engine's path rules hold: a path with .., an absolute path, a symbolic
// link out of the tree, the protected list, a path that exists, a directory.
func TestAnImportKeepsToTheTree(t *testing.T) {
	f := newTransferFixture(t, "p.t2")
	art := f.blob(t, "image/png", pngBytes)
	tree := f.tree(t, "p.t2")
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(tree, "out")))
	require.NoError(t, os.WriteFile(filepath.Join(tree, "here.txt"), []byte("mine\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(tree, "adir"), 0o755))

	for name, path := range map[string]string{
		"dotdot":    "../escape.png",
		"deep dots": "a/b/../../../escape.png",
		"absolute":  filepath.Join(outside, "abs.png"),
		"link out":  "out/planted.png",
		"git":       ".git/hooks/pre-commit",
		"protected": ".github/workflows/x.yml",
		"exists":    "here.txt",
		"directory": "adir",
		"empty":     "",
	} {
		r := f.do(t, "p.t2", "import", map[string]any{"ref": art.Ref, "path": path})
		require.NotNil(t, r.Error, "%s: %q was imported", name, path)
		assert.Nil(t, r.Fact, name)
	}
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Empty(t, entries, "nothing landed outside the tree")
	got, _ := os.ReadFile(filepath.Join(tree, "here.txt"))
	assert.Equal(t, "mine\n", string(got), "a file that was there is as it was")
	assert.NoFileExists(t, filepath.Join(filepath.Dir(tree), "escape.png"))
}

func TestAnExportKeepsToTheTree(t *testing.T) {
	f := newTransferFixture(t, "p.t3")
	tree := f.tree(t, "p.t3")
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("outside\n"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(tree, "out")))
	require.NoError(t, os.Symlink(secret, filepath.Join(tree, "peek.txt")))
	require.NoError(t, os.MkdirAll(filepath.Join(tree, "adir"), 0o755))

	for name, path := range map[string]string{
		"dotdot":   "../../etc/hosts",
		"absolute": secret,
		"link out": "out/secret.txt",
		"a link":   "peek.txt",
		"dir":      "adir",
		"missing":  "nope.png",
		"empty":    "",
	} {
		r := f.do(t, "p.t3", "export", map[string]any{"path": path})
		require.NotNil(t, r.Error, "%s: %q was exported", name, path)
	}
	held, err := f.blobs.List(context.Background(), f.ref.ID)
	require.NoError(t, err)
	assert.Empty(t, held, "no blob was made of anything outside")
}

// A blob the session does not have is not imported; what is over the bound is
// refused before a byte is written or read in.
func TestTheTransferCapsAndTheSessionsOwnBlobs(t *testing.T) {
	f := newTransferFixture(t, "p.t4")
	tree := f.tree(t, "p.t4")

	r := f.do(t, "p.t4", "import", map[string]any{"ref": "art_" + string(bytes.Repeat([]byte("0"), 64)), "path": "x.png"})
	require.NotNil(t, r.Error)
	assert.Contains(t, r.Error.Code, "not_found")
	other, err := f.blobs.Put(context.Background(), "p.other-session", "image/png", pngBytes, "person", f.clock.Now())
	require.NoError(t, err)
	r = f.do(t, "p.t4", "import", map[string]any{"ref": other.Ref, "path": "x.png"})
	require.NotNil(t, r.Error, "another session's blob is not this one's")
	assert.NoFileExists(t, filepath.Join(tree, "x.png"))

	big := f.blob(t, "application/octet-stream", bytes.Repeat([]byte{1}, coding.MaxTransferBytes+1))
	r = f.do(t, "p.t4", "import", map[string]any{"ref": big.Ref, "path": "big.bin"})
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeTransferTooLarge, r.Error.Code)
	assert.Contains(t, r.Error.Reason, fmt.Sprint(coding.MaxTransferBytes))
	assert.NoFileExists(t, filepath.Join(tree, "big.bin"))

	require.NoError(t, os.WriteFile(filepath.Join(tree, "huge.bin"), bytes.Repeat([]byte{2}, coding.MaxTransferBytes+1), 0o644))
	r = f.do(t, "p.t4", "export", map[string]any{"path": "huge.bin"})
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeTransferTooLarge, r.Error.Code)

	require.NoError(t, os.WriteFile(filepath.Join(tree, "edge.bin"), bytes.Repeat([]byte{3}, coding.MaxTransferBytes), 0o644))
	r = f.do(t, "p.t4", "export", map[string]any{"path": "edge.bin"})
	require.Nil(t, r.Error, "a file of exactly the bound goes: %+v", r.Error)
}

// A repeat of an import, the call's id sent again after a lost reply, is
// answered, not refused for the file it made.
func TestARepeatedImportIsAnswered(t *testing.T) {
	f := newTransferFixture(t, "p.t5")
	art := f.blob(t, "text/plain", []byte("hello\n"))
	ws := module.ActorScope{Session: f.ref, Actor: "p.t5", Definition: coding.Definition, Kind: domain.DefinitionActor}
	raw, _ := json.Marshal(map[string]any{"ref": art.Ref, "path": "hello.txt"})
	for i := 0; i < 2; i++ {
		out, err := f.m.For(ws, nil).Methods()["import"](context.Background(), module.CallInfo{CallID: "same", Session: f.ref, Actor: "p.t5"}, raw)
		require.NoError(t, err)
		var r reply
		require.NoError(t, json.Unmarshal(out, &r))
		require.Nil(t, r.Error, "call %d: %+v", i, r.Error)
	}
}

// The tools are the agent's where the node keeps blobs, and say what they take.
func TestTheTransferToolsAreOfferedWhereTheNodeKeepsBlobs(t *testing.T) {
	f := newTransferFixture(t, "p.t6")
	desc := map[string]string{}
	for _, x := range f.m.For(agentScope(), nil).Tools() {
		desc[x.Name] = x.Description
	}
	require.Contains(t, desc, "ws_import")
	require.Contains(t, desc, "ws_export")
	assert.Contains(t, desc["ws_import"], "art_")
	assert.Contains(t, desc["ws_export"], "read")
	assert.Contains(t, desc["ws_import"], "15728640", "the bound is said")

	none := newShellFixture(t, nil, hosts{})
	for _, x := range none.m.For(agentScope(), nil).Tools() {
		assert.NotContains(t, []string{"ws_import", "ws_export"}, x.Name, "a node with no blob store has no use for them")
	}
}
