package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/files"
)

// The two operations that move a file between the session's blobs and a
// workspace's tree (docs/2026-12-26-design-attachments.md §8): import copies
// a blob (a photo a person attached, a file an agent exported, a screenshot)
// to a path of the tree; export makes a file of the tree a blob of the session
// and answers its reference, which the agent's read shows it and a reply may
// attach. The bytes travel beside the call, never in it: the recorded call and
// the ledger hold the reference and the path, and the reply's text says sizes.
const (
	// OpImport and OpExport are the operations' names, FactImport and
	// FactExport the facts a workspace records for them.
	OpImport   = remote.OpImport
	OpExport   = remote.OpExport
	FactImport = remote.FactImport
	FactExport = remote.FactExport

	// MaxTransferBytes bounds one file either way on a workspace of this node:
	// the 15 MiB an upload may be (and under every provider's limit for a file).
	MaxTransferBytes = 15 << 20

	// CodeTransferTooLarge is a file past the bound of its place.
	CodeTransferTooLarge = remote.CodeTooLarge
)

// importIn is an import's arguments: the session blob by its reference, the
// path it goes to, relative to the workspace's root.
type importIn struct {
	Ref  string `json:"ref"`
	Path string `json:"path"`
}

// exportIn is an export's: the file, and optionally the name and the type the
// blob is given (else the file's own name, and the type its content and its
// extension say).
type exportIn struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Mime string `json:"mime"`
}

func decodeImport(args json.RawMessage) (importIn, error) {
	var in importIn
	if err := engine.DecodeArgs(args, &in); err != nil {
		return in, err
	}
	in.Ref, in.Path = strings.TrimSpace(in.Ref), strings.TrimSpace(in.Path)
	switch {
	case in.Ref == "":
		return in, domain.Invalid("ref is required: the art_… reference of the file to copy in", domain.FieldDetail("ref", "required", "a file of this session"))
	case in.Path == "":
		return in, domain.Invalid("path is required: where the file goes, relative to the workspace's root", domain.FieldDetail("path", "required", "a file path"))
	}
	return in, nil
}

func decodeExport(args json.RawMessage) (exportIn, error) {
	var in exportIn
	if err := engine.DecodeArgs(args, &in); err != nil {
		return in, err
	}
	in.Path = strings.TrimSpace(in.Path)
	if in.Path == "" {
		return in, domain.Invalid("path is required: the file to copy out, relative to the workspace's root", domain.FieldDetail("path", "required", "a file path"))
	}
	return in, nil
}

// transferTooLarge is the refusal of a file past a bound.
func transferTooLarge(what string, size, limit int64) error {
	return domain.New(CodeTransferTooLarge, fmt.Sprintf("%s is %d bytes, past the %d bytes a file is moved between a workspace and the session: "+
		"copy a smaller file", what, size, limit)).WithRetryable(false)
}

// importSource reads the session's blob ref: the bytes, and the record (its
// type). Only this session's own blobs are reachable, and one past the bound
// is refused before it is read.
func (m *Module) importSource(ctx context.Context, w Workspace, ref string) (domain.Artifact, []byte, error) {
	if m.d.Blobs == nil {
		return domain.Artifact{}, nil, domain.New("unavailable.coding_blobs", "this node keeps no files, so there is nothing to import").WithRetryable(false)
	}
	gone := func(err error) error {
		if domain.HasCode(err, "not_found") {
			return domain.New("not_found.artifact", "this session has no file "+ref+": give the art_… reference of a file attached to a message, "+
				"exported from a workspace, or shown to you as a screenshot").WithRetryable(false)
		}
		return err
	}
	art, err := m.d.Blobs.Stat(ctx, w.Session, ref)
	if err != nil {
		return domain.Artifact{}, nil, gone(err)
	}
	if art.Bytes > MaxTransferBytes {
		return domain.Artifact{}, nil, transferTooLarge(ref, art.Bytes, MaxTransferBytes)
	}
	art, data, err := m.d.Blobs.Get(ctx, w.Session, ref)
	if err != nil {
		return domain.Artifact{}, nil, gone(err)
	}
	return art, data, nil
}

// importedReply is the reply of an import that made path (root-relative) of
// the blob art: its words, its fact, and the tree as dirty. Nothing of the
// bytes is in it.
func importedReply(rel string, art domain.Artifact, n int, repeated bool, state engine.StateDelta) engine.Reply {
	text := fmt.Sprintf("imported %s as %s (%d bytes, %s)", art.Ref, rel, n, art.Mime)
	body := map[string]any{"path": rel, "ref": art.Ref, "mime": art.Mime, "bytes": n, "created": true}
	if repeated {
		text += "; already imported: a repeated call"
		body["repeated"] = true
	}
	state.Dirty = engine.Yes(true)
	return engine.Reply{
		Result: mustJSON(map[string]any{"path": rel, "ref": art.Ref, "mime": art.Mime, "bytes": n, "text": text}),
		Fact:   &engine.Fact{Kind: FactImport, Body: mustJSON(body)},
		State:  state,
	}
}

// importFile is the import on a tree of this node: the engine's own path rules
// (t.Resolve), its write (the quota, the change lock, the receipt that answers
// a repeat of the call), and a file made, never overwritten.
func (m *Module) importFile(ctx context.Context, call engine.Call, w Workspace, t *files.Tree, args json.RawMessage) (engine.Reply, error) {
	in, err := decodeImport(args)
	if err != nil {
		return engine.Reply{}, err
	}
	art, data, err := m.importSource(ctx, w, in.Ref)
	if err != nil {
		return engine.Reply{}, err
	}
	if _, _, err := t.Resolve(in.Path, true); err != nil {
		return engine.Reply{}, err
	}
	res, err := t.Write(ctx, files.WriteArgs{Path: in.Path, Content: string(data), Call: call.ID})
	repeated := false
	var rep *files.Repeated
	switch {
	case errors.As(err, &rep):
		repeated = true
		res.Path = rep.Receipt.Files[0].Path
	case domain.HasCode(err, "conflict.unread_overwrite"), domain.HasCode(err, "conflict.stale_read"):
		return engine.Reply{}, domain.Conflict(CodeTransferExists, in.Path+" exists, and an import makes a file, never replaces one: import to another path, "+
			"or remove it first with ws_shell").WithRetryable(false)
	case err != nil:
		return engine.Reply{}, err
	}
	return importedReply(res.Path, art, len(data), repeated, engine.StateDelta{}), nil
}

// CodeTransferExists is an import onto a path that holds a file.
const CodeTransferExists = "conflict.exists"

// exportFile is the export on a tree of this node: the path rules, then the
// file read through a descriptor that is the file the rules resolved (a path
// that became a link, or a file another name reaches, in between is refused).
func (m *Module) exportFile(ctx context.Context, w Workspace, t *files.Tree, args json.RawMessage) (engine.Reply, error) {
	in, err := decodeExport(args)
	if err != nil {
		return engine.Reply{}, err
	}
	abs, rel, err := t.Resolve(in.Path, false)
	if err != nil {
		return engine.Reply{}, err
	}
	data, err := readWhole(abs, rel)
	if err != nil {
		return engine.Reply{}, err
	}
	return m.keepExport(ctx, w, rel, in, data, engine.StateDelta{})
}

// readWhole reads the regular file at abs, bounded by MaxTransferBytes.
func readWhole(abs, rel string) ([]byte, error) {
	f, err := os.Open(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, domain.NotFound("file", rel)
		}
		return nil, domain.Unavailable("coding: "+rel+" could not be opened", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, domain.Unavailable("coding: "+rel+" could not be read", err)
	}
	if li, err := os.Lstat(abs); err != nil || !os.SameFile(fi, li) || !li.Mode().IsRegular() {
		return nil, domain.Invalid(rel+" is not a plain file (a directory, or a link that changed): give the path of a file", domain.FieldDetail("path", "not_file", rel))
	}
	if fi.Size() > MaxTransferBytes {
		return nil, transferTooLarge(rel, fi.Size(), MaxTransferBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxTransferBytes+1))
	if err != nil {
		return nil, domain.Unavailable("coding: "+rel+" could not be read", err)
	}
	if len(data) > MaxTransferBytes {
		return nil, transferTooLarge(rel, int64(len(data)), MaxTransferBytes)
	}
	return data, nil
}

// keepExport puts the bytes of the file rel in the session's blobs and answers
// its reference. Under a workspace on a host the bytes are what the host's read
// gave, proven the file's (remote.exportFile).
func (m *Module) keepExport(ctx context.Context, w Workspace, rel string, in exportIn, data []byte, state engine.StateDelta) (engine.Reply, error) {
	if m.d.Blobs == nil {
		return engine.Reply{}, domain.New("unavailable.coding_blobs", "this node keeps no files, so there is nowhere to export to").WithRetryable(false)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = path.Base(rel)
	}
	typ, err := exportType(rel, in.Mime, data)
	if err != nil {
		return engine.Reply{}, err
	}
	art, err := m.d.Blobs.Put(ctx, w.Session, typ, data, Name, m.d.Clock.Now())
	if err != nil {
		return engine.Reply{}, err
	}
	text := fmt.Sprintf("exported %s as %s (%d bytes, %s): read it with read, or attach it to a reply", rel, art.Ref, len(data), typ)
	body := map[string]any{"path": rel, "ref": art.Ref, "name": name, "mime": typ, "bytes": len(data)}
	return engine.Reply{
		Result: mustJSON(map[string]any{"path": rel, "ref": art.Ref, "name": name, "mime": typ, "bytes": len(data), "text": text}),
		Fact:   &engine.Fact{Kind: FactExport, Body: mustJSON(body)},
		State:  state,
	}, nil
}

// exportType is the media type of an exported file: the one asked for (well
// formed), else what its bytes say where they are a picture or a PDF, else what
// its extension says, else what its bytes sniff as (parameters left off).
func exportType(rel, asked string, data []byte) (string, error) {
	if asked = strings.TrimSpace(asked); asked != "" {
		t, _, err := mime.ParseMediaType(asked)
		if err != nil {
			return "", domain.Invalid("mime is a media type such as image/png", domain.FieldDetail("mime", "format", asked))
		}
		return t, nil
	}
	sniffed, _, _ := strings.Cut(http.DetectContentType(data), ";")
	if strings.HasPrefix(sniffed, "image/") || sniffed == "application/pdf" {
		return sniffed, nil
	}
	if t, _, err := mime.ParseMediaType(mime.TypeByExtension(path.Ext(rel))); err == nil && t != "" {
		return t, nil
	}
	return sniffed, nil
}

// finishTransfer words the reply of a host's import or export in the module's
// terms: an import's with the blob it came from, an export's with the blob the
// bytes it read became (the reference the agent reads or attaches). Any other
// operation's reply is as it was.
func (m *Module) finishTransfer(ctx context.Context, w Workspace, op string, args json.RawMessage, r engine.Reply, art domain.Artifact, kept []byte) (engine.Reply, error) {
	var got struct {
		Path  string `json:"path"`
		Bytes int    `json:"bytes"`
	}
	switch op {
	case OpImport:
		_ = json.Unmarshal(r.Result, &got)
		return importedReply(got.Path, art, got.Bytes, false, r.State), nil
	case OpExport:
		_ = json.Unmarshal(r.Result, &got)
		in, err := decodeExport(args)
		if err != nil {
			return engine.Reply{}, err
		}
		return m.keepExport(ctx, w, got.Path, in, kept, r.State)
	}
	return r, nil
}
