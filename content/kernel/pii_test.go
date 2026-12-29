package kernel_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/kernel"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/domain/piitest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// the sealing codec with a PII detector over memory and SQLite: a flagged
// control field is sealed and found by its keyed digest (coordtest.RunPII,
// the same scenarios on Postgres in store/postgres)

func TestAFlaggedControlFieldIsSealedAndFoundByDigestOnMemory(t *testing.T) {
	coordtest.RunPII(t, func(t *testing.T) coordtest.PIIStores {
		raw := memory.NewCoordinationStore()
		return coordtest.PIIStores{Sealed: coordtest.Stating(kernel.Seal(raw, realCipher()).WithPIIDetector(piitest.NewMemory())), Raw: raw}
	})
}

func TestAFlaggedControlFieldIsSealedAndFoundByDigestOnSQLite(t *testing.T) {
	coordtest.RunPII(t, func(t *testing.T) coordtest.PIIStores {
		raw, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = raw.Close() })
		return coordtest.PIIStores{Sealed: coordtest.Stating(kernel.Seal(raw, realCipher()).WithPIIDetector(piitest.NewMemory())), Raw: raw}
	})
}

// piiSession is a session of one root with the external id given.
func piiSession(id, external string) (domain.Session, domain.Agent) {
	root := domain.Agent{ID: id + ".root", SessionID: id, DefinitionURN: "care:root:1", Status: domain.AgentInitializing,
		State: json.RawMessage(`{}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0, Content: owner}
	ses := domain.Session{ID: id, Status: domain.SessionRunning, EntryAgent: root.ID, CreatedAt: t0, ExternalID: external,
		Definition: domain.Definition{App: "care", Partition: "ashfall", Release: "1.0.0", Build: "d1",
			Manifest: json.RawMessage(`{"app":"care","roots":["root"],"agents":{"root":{"modules":{}}}}`)}}
	return ses, root
}

// With the detector down, a write of a control field fails retryably and
// writes nothing: an unchecked value is not stored clear.
func TestAControlFieldIsNeverWrittenWhenTheDetectorIsDown(t *testing.T) {
	ctx := context.Background()
	det := piitest.NewMemory()
	raw := memory.NewCoordinationStore()
	s := kernel.Seal(raw, realCipher()).WithPIIDetector(det)
	det.SetDown(true)
	ses, root := piiSession("care.down", "order-1042")
	err := s.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIDetectorUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	_, err = raw.GetSession(ctx, "care.down")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing was written: %v", err)
}

// No detector, or the default: the codec asks no one and a value is stored as it was.
func TestWithNoDetectorAControlFieldIsStoredClear(t *testing.T) {
	ctx := context.Background()
	raw := memory.NewCoordinationStore()
	for i, s := range []domain.CoordinationStore{kernel.Seal(raw, realCipher()), kernel.Seal(raw, realCipher()).WithPIIDetector(domain.NoPII{})} {
		ses, root := piiSession(fmt.Sprintf("care.clear%d", i), fmt.Sprintf("ann%d@example.com", i))
		require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
		got, err := raw.GetSession(ctx, ses.ID)
		require.NoError(t, err)
		assert.Equal(t, ses.ExternalID, got.ExternalID)
		assert.Empty(t, got.ExternalSealed)
	}
}

// What the SQLite file holds, byte for byte (the database and its journal):
// not the text of a flagged field, in any table.
func TestAFlaggedControlFieldIsInNoByteOfTheSQLiteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	raw, err := sqlite.Open(path)
	require.NoError(t, err)
	coordtest.PIIPlant(t, coordtest.Stating(kernel.Seal(raw, realCipher()).WithPIIDetector(piitest.NewMemory())), "ann@example.com", "bob@example.org")
	files, err := filepath.Glob(path + "*")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "ann@example.com", f)
		assert.NotContains(t, string(b), "bob@example.org", f)
	}
	require.NoError(t, raw.Close())
	// the control: the same plant with no detector leaves the text in the file
	path2 := filepath.Join(dir, "clear.db")
	clear, err := sqlite.Open(path2)
	require.NoError(t, err)
	coordtest.PIIPlant(t, coordtest.Stating(kernel.Seal(clear, realCipher())), "ann@example.com", "bob@example.org")
	files, _ = filepath.Glob(path2 + "*")
	found := false
	for _, f := range files {
		b, _ := os.ReadFile(f)
		found = found || strings.Contains(string(b), "ann@example.com")
	}
	assert.True(t, found, "the dump would have shown the text had the detector been off")
	require.NoError(t, clear.Close())
}
