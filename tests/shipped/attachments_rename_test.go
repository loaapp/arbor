package shipped_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A user message carries `payload.attachments` ([{ref, name, mime?}]); the
// `payload.artifacts` list of refs it replaced is gone everywhere, with no
// alias (docs/2026-12-26-design-attachments.md §5.1, wave A1): the node, the
// loop, the SDK, @arbor/client, the CLI and the documents that describe them.
// "artifact" stays the artifacts module's word (its kinds, `ctx.artifacts`,
// `uses.artifacts`), and the blob route's path; what went is the message's
// field, the client's and the CLI's names for it.
//
// Not read: dated records (docs/YYYY-MM-DD-*: what was true when they were
// written), the history files, the console's handoff entries (which say what
// the old name was), the console's sources (its own session's) and the
// dependency and build directories.
var renamedAway = []*regexp.Regexp{
	regexp.MustCompile(`payload\.artifacts`),
	regexp.MustCompile(`body\.artifacts`),
	regexp.MustCompile(`"artifacts":\s*(refs|\[\]string|artifacts)\b`),
	regexp.MustCompile(`arbor session artifact\b`),
	regexp.MustCompile(`--artifact[ =]`),
	regexp.MustCompile(`\bSessionArtifacts\b`),
	regexp.MustCompile(`\bStoredArtifact\b`),
	regexp.MustCompile(`\bsession\.artifacts\b`),
	regexp.MustCompile(`\bcheckArtifactRefs\b|\bwithArtifactRefs\b|\bmessageArtifacts\b`),
}

func TestTheMessagesArtifactsFieldIsGoneEverywhere(t *testing.T) {
	skipDir := map[string]bool{".git": true, "node_modules": true, "dist": true, "web": true, "testdata": true, ".claude": true}
	skipFile := regexp.MustCompile(`^docs/(\d{4}-\d{2}-\d{2}-.*|history\.md|tasks-history\.md|console-handoff\.md|console-handoff/.*|site/.*)$`)
	ext := map[string]bool{".go": true, ".ts": true, ".tsx": true, ".md": true, ".json": true, ".yml": true, ".yaml": true, ".sh": true}
	var hits []string
	self := "tests/shipped/attachments_rename_test.go"
	err := filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(repoRoot, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if skipDir[d.Name()] && rel != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == self || skipFile.MatchString(rel) || !ext[filepath.Ext(p)] {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(raw), "\n") {
			for _, re := range renamedAway {
				if re.MatchString(line) {
					hits = append(hits, rel+":"+strconv.Itoa(i+1)+": "+strings.TrimSpace(line))
				}
			}
		}
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, hits, "the message's field is payload.attachments; the old names are renamed, not aliased")
}
