package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
)

// The two operations that move a file between the node's session blobs and a
// workspace's tree (docs/2026-12-26-design-attachments.md §8). workspace/1 has
// no tool that writes or reads bytes: its `upload` and `download` are in the
// contract and no daemon builds them (they wait on a link maker an embedder
// supplies). So an import is the daemon's `write` of the file as text, and an
// export the daemon's `read` of it, and what neither can carry is refused,
// saying so.
const (
	// OpImport and OpExport are the operations' names.
	OpImport = "import"
	OpExport = "export"
	// FactImport and FactExport are their facts.
	FactImport = "coding.import"
	FactExport = "coding.export"
	// WriteBytes is what one call of a host's write carries: the contract's
	// 64 KiB of text. A larger import is refused here, before it is sent.
	WriteBytes = 64 << 10
	// ExportBytes is the most an export puts together from the host's pages
	// of its read (a page is at most 2000 lines or 50 KiB): 256 KiB.
	ExportBytes = 256 << 10
)

// importFile writes the blob as the file at path, which must not exist (the
// version the write is held to is absent), as the daemon's write of its text.
func (r *run) importFile() (engine.Reply, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	if a.Path == "" {
		return engine.Reply{}, domain.Invalid("path is required: where the file goes, relative to the workspace's root", domain.FieldDetail("path", "required", "a file path"))
	}
	data := r.req.Blob
	if len(data) > WriteBytes {
		return engine.Reply{}, refused(CodeTooLarge, fmt.Sprintf(
			"the file is %d bytes, past the %d bytes one call of a workspace on a host carries (workspace/1's write; its upload tool, which takes more, is in the contract and no daemon has it yet): "+
				"import a smaller file, or have a command in the workspace fetch it", len(data), WriteBytes))
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return engine.Reply{}, refused(CodeBinary,
			"the file is not text, and a workspace on a host takes text only: workspace/1's write carries text, and its upload tool, which carries bytes, is not built by any daemon yet. "+
				"Import it into a workspace on this node, or have a command in the workspace fetch it")
	}
	rep, err := r.writeTo(a.Path, string(data), absent)
	if err != nil {
		return engine.Reply{}, err
	}
	rep.State.Shown = nil // the workspace was shown nothing of it
	var d struct {
		Path string `json:"path"`
	}
	_ = jsonInto(rep.Result, &d)
	rep.Result = mustJSON(map[string]any{"path": d.Path, "bytes": len(data)})
	rep.Fact = &engine.Fact{Kind: FactImport, Body: mustJSON(map[string]any{"path": d.Path, "bytes": len(data), "created": true})}
	return rep, nil
}

// exportFile reads the file through the daemon's read, page after page, and
// hands the node its bytes when they are proven the file's: the read shows
// lines as `N: text` and cuts a long one, and the version it names is the
// SHA-256 of the whole file, so the bytes put back together are the file's
// only if they hash to it.
func (r *run) exportFile() (engine.Reply, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	if a.Path == "" {
		return engine.Reply{}, domain.Invalid("path is required: the file to export, relative to the workspace's root", domain.FieldDetail("path", "required", "a file path"))
	}
	if r.req.Take == nil {
		return engine.Reply{}, domain.Internal("remote: an export has nowhere to put the bytes", nil)
	}
	var lines []string
	var ver, rel string
	size := 0
	for offset := int64(1); ; {
		args := map[string]any{"path": a.Path}
		if offset > 1 {
			args["offset"] = offset
		}
		res, err := r.invoke("read", args, false, false)
		if err != nil {
			return engine.Reply{}, notBytes(err)
		}
		var d readResult
		if err := into("read", res, readForm, &d); err != nil {
			return engine.Reply{}, err
		}
		if ver == "" {
			ver, rel = d.Version, d.Path
		} else if d.Version != ver {
			return engine.Reply{}, refused(CodeInexact, rel+" changed while it was read: export it again")
		}
		if d.TotalLines == 0 {
			break
		}
		page := strings.Split(strings.TrimSuffix(d.Content, "\n"), "\n")
		for _, l := range page {
			lines = append(lines, lineNumber.ReplaceAllString(l, ""))
			size += len(l) + 1
		}
		if size > ExportBytes*2 { // the numbers and a cut line make the page longer than the file
			return engine.Reply{}, tooLargeExport(rel)
		}
		if !d.Cut {
			break
		}
		offset = d.NextOffset
	}
	data, ok := wholeFile(lines, ver)
	if !ok {
		return engine.Reply{}, refused(CodeInexact, rel+" could not be copied exactly: the host's read shows a file's lines numbered, cuts a line past 2000 characters and drops a line's carriage return, "+
			"and what it showed does not hash to the version it names (a long line, or mixed line endings). Copy it with a command in the workspace")
	}
	if len(data) > ExportBytes {
		return engine.Reply{}, tooLargeExport(rel)
	}
	r.req.Take(data)
	return engine.Reply{Result: mustJSON(map[string]any{"path": rel, "bytes": len(data)}),
		Fact: &engine.Fact{Kind: FactExport, Body: mustJSON(map[string]any{"path": rel, "bytes": len(data)})}}, nil
}

func tooLargeExport(rel string) error {
	return refused(CodeTooLarge, fmt.Sprintf("%s is past the %d bytes the node puts together from a host's read (workspace/1's download tool, which takes more, is in the contract and no daemon has it yet): "+
		"export a smaller file", rel, ExportBytes))
}

// notBytes words the refusals of the host's read that mean the file is not
// text (or an image, which the read shows and does not hand over).
func notBytes(err error) error {
	e := domain.As(err)
	if e == nil {
		return err
	}
	if strings.HasPrefix(e.Code, "req.invalid.binary") || strings.HasPrefix(e.Code, "req.invalid.image") {
		return refused(CodeBinary, "the file is not text, and a workspace on a host can be read as text only: workspace/1's read shows text, and its download tool, which carries bytes, is not built by any daemon yet. "+
			"Export it from a workspace on this node")
	}
	return err
}

// lineNumber is the `N: ` the host's read puts before each line.
var lineNumber = regexp.MustCompile(`^ *[0-9]+: ?`)

// wholeFile is the file the lines are, as the bytes whose SHA-256 the version
// names (its first 12 hexadecimal characters), or false when no way of
// joining them is: the host's read drops each line's ending, so the file's own
// (LF or CRLF, a last one or none) is the one that hashes to the version.
func wholeFile(lines []string, ver string) ([]byte, bool) {
	if len(lines) == 0 {
		return candidate(nil, ver)
	}
	for _, sep := range []string{"\n", "\r\n"} {
		body := strings.Join(lines, sep)
		for _, end := range []string{sep, ""} {
			if b, ok := candidate([]byte(body+end), ver); ok {
				return b, true
			}
		}
	}
	return nil, false
}

func candidate(b []byte, ver string) ([]byte, bool) {
	sum := sha256.Sum256(b)
	if strings.HasPrefix(hex.EncodeToString(sum[:]), ver) && ver != "" {
		return b, true
	}
	return nil, false
}
