package archive_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/domain"
)

// The reader of version N reads every version from the baseline's by a chain
// of pure line upgraders (docs/2026-12-29-design-migrations.md §9, M-D6). No
// archive version has been released and the baseline is not cut (M8), so the
// chain is exercised on a synthetic history: a version N-1 in which a member
// of a ledger row is named differently, and the upgrader that renames it.

// syntheticChain is the current version as version N and a made-up N-1 whose
// ledger rows call "OriginPos" "Origin".
func syntheticChain() archive.Chain {
	return archive.Chain{
		Baseline: archive.Version - 1,
		Version:  archive.Version,
		Upgrade: map[int]archive.Upgrader{
			archive.Version - 1: func(kind string, rec map[string]json.RawMessage) error {
				if kind == archive.KindEntry {
					if v, ok := rec["Origin"]; ok {
						rec["OriginPos"] = v
						delete(rec, "Origin")
					}
				}
				return nil
			},
		},
	}
}

// previousVersionOf writes a as version N-1 would have: the header says so
// and a ledger row's OriginPos is named Origin.
func previousVersionOf(t *testing.T, a []byte) ([]byte, bool) {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(a))
	require.NoError(t, err)
	all, err := io.ReadAll(gz)
	require.NoError(t, err)
	var out bytes.Buffer
	renamed := false
	for _, l := range bytes.Split(bytes.TrimRight(all, "\n"), []byte("\n")) {
		l = bytes.Replace(l, []byte(fmt.Sprintf(`"version":%d`, archive.Version)), []byte(fmt.Sprintf(`"version":%d`, archive.Version-1)), 1)
		if bytes.HasPrefix(l, []byte(`{"kind":"entry"`)) {
			l = bytes.Replace(l, []byte(`"OriginPos":`), []byte(`"Origin":`), 1)
			renamed = renamed || bytes.Contains(l, []byte(`"Origin":`))
		}
		out.Write(l)
		out.WriteByte('\n')
	}
	return gzippedBytes(t, out.Bytes()), renamed
}

func gzippedBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, err := w.Write(b)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return buf.Bytes()
}

// An archive written at N-1 reads through the current reader as what it
// would have been at N.
func TestAnArchiveWrittenAtTheVersionBeforeReadsThroughTheChain(t *testing.T) {
	var sawOrigin bool
	for seed := int64(1); seed <= 60; seed++ {
		want := gen(rand.New(rand.NewSource(seed)))
		var cur bytes.Buffer
		require.NoError(t, archive.Write(&cur, want))
		old, renamed := previousVersionOf(t, cur.Bytes())
		sawOrigin = sawOrigin || renamed
		// the current reader, whose chain has none from N-1, refuses it
		_, err := archive.Read(bytes.NewReader(old))
		var ve *archive.VersionError
		require.True(t, errors.As(err, &ve), "seed %d: %v", seed, err)

		got, err := archive.ReadChain(bytes.NewReader(old), syntheticChain())
		require.NoError(t, err, "seed %d", seed)
		require.Equal(t, want, got, "seed %d", seed)
	}
	require.True(t, sawOrigin, "the generator writes a ledger row with an OriginPos, so the upgrader had something to rename")
}

// The streaming reader upgrades a line as it reads it, and says the current
// version in its header.
func TestTheStreamingReaderUpgradesEachLine(t *testing.T) {
	want := gen(rand.New(rand.NewSource(7)))
	var cur bytes.Buffer
	require.NoError(t, archive.Write(&cur, want))
	old, _ := previousVersionOf(t, cur.Bytes())
	r, err := archive.NewReaderChain(bytes.NewReader(old), syntheticChain())
	require.NoError(t, err)
	assert.Equal(t, archive.Version, r.Header().Version)
	var entries []domain.LedgerEntry
	for {
		rec, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		if rec.Kind == archive.KindEntry {
			entries = append(entries, rec.Entry)
		}
	}
	assert.Equal(t, want.Entries, entries)
}

// A version below the chain's baseline is refused, as a version above the
// current one is: the one place the old rule's refusal survives.
func TestAVersionOutsideTheChainIsRefused(t *testing.T) {
	c := syntheticChain()
	for _, v := range []int{c.Baseline - 1, c.Version + 1, 3} {
		_, err := archive.ReadChain(gzipped(t, []byte(fmt.Sprintf(`{"kind":"header","header":{"format":"arbor.session-archive","version":%d}}`+"\n", v))), c)
		var ve *archive.VersionError
		require.True(t, errors.As(err, &ve), "version %d: %v", v, err)
		assert.Equal(t, v, ve.Found)
		assert.Equal(t, c.Version, ve.Reads)
	}
	for _, v := range []int{c.Baseline, c.Version} {
		_, err := archive.ReadChain(gzipped(t, []byte(fmt.Sprintf(`{"kind":"header","header":{"format":"arbor.session-archive","version":%d}}`+"\n", v))), c)
		require.NoError(t, err, "version %d", v)
	}
}

// A chain with a missing link is a defect of the build, told when the reader
// is made, not at the line that needed it.
func TestAChainWithAMissingUpgraderIsRefused(t *testing.T) {
	_, err := archive.ReadChain(gzipped(t, []byte(fmt.Sprintf(`{"kind":"header","header":{"format":"arbor.session-archive","version":%d}}`+"\n", archive.Version))),
		archive.Chain{Baseline: archive.Version - 2, Version: archive.Version, Upgrade: map[int]archive.Upgrader{archive.Version - 1: func(string, map[string]json.RawMessage) error { return nil }}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), strconv.Itoa(archive.Version-2))
}

// An upgrader sees numbers as they were written: a position past 2^53 is not
// rounded by the trip through a generic value.
func TestAnUpgraderKeepsBigNumbersWhole(t *testing.T) {
	c := archive.Chain{Baseline: 1, Version: 2, Upgrade: map[int]archive.Upgrader{1: func(string, map[string]json.RawMessage) error { return nil }}}
	raw := `{"kind":"header","header":{"format":"arbor.session-archive","version":1,"head":9007199254740993}}` + "\n"
	r, err := archive.NewReaderChain(gzipped(t, []byte(raw)), c)
	require.NoError(t, err)
	assert.Equal(t, int64(9007199254740993), r.Header().Head)
}

// The current chain is whole from its baseline, and every version from the
// baseline has its golden file, which reads through the chain as the current
// shape: the golden of a released version is kept forever (M-D6).
func TestTheCurrentChainIsWholeAndEveryVersionHasItsGolden(t *testing.T) {
	c := archive.CurrentChain()
	require.Equal(t, archive.Version, c.Version)
	require.LessOrEqual(t, c.Baseline, c.Version)
	for v := c.Baseline; v < c.Version; v++ {
		require.Contains(t, c.Upgrade, v, "an upgrader from version %d", v)
	}
	assert.Len(t, c.Upgrade, c.Version-c.Baseline, "no upgrader outside the baseline and the version")

	files, err := filepath.Glob(filepath.Join("testdata", "golden-v*.jsonl"))
	require.NoError(t, err)
	have := map[int]bool{}
	re := regexp.MustCompile(`golden-v(\d+)\.jsonl$`)
	for _, f := range files {
		m := re.FindStringSubmatch(f)
		require.NotNil(t, m, f)
		v, _ := strconv.Atoi(m[1])
		have[v] = true
	}
	var missing []int
	for v := c.Baseline; v <= c.Version; v++ {
		if !have[v] {
			missing = append(missing, v)
		}
	}
	sort.Ints(missing)
	require.Empty(t, missing, "a golden file testdata/golden-v<N>.jsonl for each version the reader reads")

	current, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("golden-v%d.jsonl", c.Version)))
	require.NoError(t, err)
	want, err := archive.Read(gzipped(t, current))
	require.NoError(t, err)
	for v := c.Baseline; v < c.Version; v++ {
		b, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("golden-v%d.jsonl", v)))
		require.NoError(t, err)
		got, err := archive.Read(gzipped(t, b))
		require.NoError(t, err, "golden-v%d reads through the current chain", v)
		assert.Equal(t, want, got, "golden-v%d reads as the current golden", v)
	}
	var probe struct{ Header struct{ Version int } }
	first, _, _ := bytes.Cut(current, []byte("\n"))
	require.NoError(t, json.Unmarshal(first, &probe))
	assert.Equal(t, c.Version, probe.Header.Version, "the current golden says the current version")
}
