package kernel_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/kernel"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// BenchmarkCommitStep measures the commit path (a message in, a claim, a step carrying a
// 2 KiB result, 1 KiB of state, a projection, a note and a 1 KiB send, the
// release) with the content sealed against not: the cost of the codec on the
// hottest write of the kernel, on the memory store (the codec alone) and on
// SQLite (the codec and a real store). The numbers go in wave C3's pull
// request.
func BenchmarkCommitStep(b *testing.B) {
	stores := map[string]func(b *testing.B) domain.CoordinationStore{
		"memory": func(b *testing.B) domain.CoordinationStore { return memory.NewCoordinationStore() },
		"sqlite": func(b *testing.B) domain.CoordinationStore {
			st, err := sqlite.Open(filepath.Join(b.TempDir(), "arbor.db"))
			require.NoError(b, err)
			b.Cleanup(func() { _ = st.Close() })
			return st
		},
	}
	for _, name := range []string{"memory", "sqlite"} {
		for _, mode := range []string{"plain", "sealed"} {
			b.Run(name+"/"+mode, func(b *testing.B) {
				inner := stores[name](b)
				var store domain.CoordinationStore = kernel.Wrap(inner)
				if mode == "sealed" {
					store = kernel.Seal(inner, realCipher())
				}
				benchCommit(b, store)
			})
		}
	}
}

func benchCommit(b *testing.B, store domain.CoordinationStore) {
	ctx := context.Background()
	root := domain.Agent{ID: "care.root", SessionID: "care.bench", DefinitionURN: "care:root:1", Status: domain.AgentInitializing,
		State: json.RawMessage(`{}`), MaxLifetimeAt: t0.Add(1000 * time.Hour), CreatedAt: t0, Content: owner}
	ses := domain.Session{ID: "care.bench", Status: domain.SessionRunning, EntryAgent: root.ID, CreatedAt: t0,
		Definition: domain.Definition{App: "care", Partition: "ashfall", Release: "1.0.0", Build: "d1",
			Manifest: json.RawMessage(`{"app":"care","roots":["root"],"agents":{"root":{"modules":{}}}}`), Params: json.RawMessage(`{}`)}}
	boot := domain.Message{ID: "boot", SessionID: ses.ID, ToAgent: root.ID, Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: t0, CreatedAt: t0, Content: owner}
	require.NoError(b, store.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil))
	text := strings.Repeat("x", 1024)
	result := json.RawMessage(`[{"type":"message","text":"` + text + text + `"}]`)
	state := json.RawMessage(`{"history":"` + text + `"}`)
	send := json.RawMessage(`{"text":"` + text + `"}`)
	note := []domain.Note{{Type: "loop.note", Body: json.RawMessage(`{"why":"bench"}`)}}
	projection := json.RawMessage(`{"status":{"text":"working"},"summary":"bench"}`)
	now := t0
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		now = now.Add(time.Second)
		if _, _, err := store.InsertMessage(ctx, domain.Message{ID: "m" + strconv.Itoa(i), SessionID: ses.ID, ToAgent: root.ID, Kind: domain.KindUserMsg,
			Payload: send, DeliverAt: now, CreatedAt: now, Content: owner}, now); err != nil {
			b.Fatalf("insert: %v", err)
		}
		c, ok, err := store.ClaimAgent(ctx, root.ID, "node-a", time.Minute, now)
		if err != nil || !ok {
			b.Fatalf("claim: %v %v", ok, err)
		}
		if err := store.CommitStep(ctx, domain.StepCommit{SessionID: ses.ID, Content: owner, AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
			Out: domain.Step{Recorded: result, Notes: note, State: state, Projection: projection, Status: domain.AgentRunning, Consumed: seqsOf(c.Due), Done: true,
				Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: send}}}}, now); err != nil {
			b.Fatalf("commit: %v", err)
		}
		if err := store.ReleaseLease(ctx, root.ID, c.Agent.Epoch); err != nil {
			b.Fatalf("release: %v", err)
		}
	}
}

// BenchmarkForkSession measures a fork of a session of 60 steps, each with a
// 2 KiB result and a send that name the root actor, so the fork renames the
// id inside every one: the codec reads the origin, plans the fork in
// plaintext and seals each value it changed (sealed), against the store's own
// rename (plain). Memory is the codec alone, SQLite a real store. The numbers
// go in wave C4's pull request.
func BenchmarkForkSession(b *testing.B) {
	for _, name := range []string{"memory", "sqlite"} {
		for _, mode := range []string{"plain", "sealed"} {
			b.Run(name+"/"+mode, func(b *testing.B) {
				var inner domain.CoordinationStore = memory.NewCoordinationStore()
				if name == "sqlite" {
					st, err := sqlite.Open(filepath.Join(b.TempDir(), "arbor.db"))
					require.NoError(b, err)
					b.Cleanup(func() { _ = st.Close() })
					inner = st
				}
				var store domain.CoordinationStore = kernel.Wrap(inner)
				if mode == "sealed" {
					store = kernel.Seal(inner, realCipher())
				}
				benchFork(b, store)
			})
		}
	}
}

func benchFork(b *testing.B, store domain.CoordinationStore) {
	ctx := context.Background()
	root := domain.Agent{ID: "care.root", SessionID: "care.bench", DefinitionURN: "care:root:1", Status: domain.AgentInitializing,
		State: json.RawMessage(`{}`), MaxLifetimeAt: t0.Add(1000 * time.Hour), CreatedAt: t0, Content: owner}
	ses := domain.Session{ID: "care.bench", Status: domain.SessionRunning, EntryAgent: root.ID, CreatedAt: t0,
		Definition: domain.Definition{App: "care", Partition: "ashfall", Release: "1.0.0", Build: "d1",
			Manifest: json.RawMessage(`{"app":"care","roots":["root"],"agents":{"root":{"modules":{}}}}`), Params: json.RawMessage(`{}`)}}
	boot := domain.Message{ID: "boot", SessionID: ses.ID, ToAgent: root.ID, Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: t0, CreatedAt: t0, Content: owner}
	require.NoError(b, store.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil))
	text := strings.Repeat("x", 1024)
	result := json.RawMessage(`[{"type":"message","text":"` + text + ` care.root ` + text + `"}]`)
	state := json.RawMessage(`{"owner":"care.root","history":"` + text + `"}`)
	send := json.RawMessage(`{"text":"` + text + `","from":"care.root"}`)
	now := t0
	for i := 0; i < 60; i++ {
		now = now.Add(time.Second)
		_, _, err := store.InsertMessage(ctx, domain.Message{ID: "m" + strconv.Itoa(i), SessionID: ses.ID, ToAgent: root.ID, Kind: domain.KindUserMsg,
			Payload: send, DeliverAt: now, CreatedAt: now, Content: owner}, now)
		require.NoError(b, err)
		c, ok, err := store.ClaimAgent(ctx, root.ID, "node-a", time.Minute, now)
		require.NoError(b, err)
		require.True(b, ok)
		require.NoError(b, store.CommitStep(ctx, domain.StepCommit{SessionID: ses.ID, Content: owner, AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
			Out: domain.Step{Recorded: result, State: state, Status: domain.AgentRunning, Consumed: seqsOf(c.Due), Done: true,
				Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: send}}}}, now))
		require.NoError(b, store.ReleaseLease(ctx, root.ID, c.Agent.Epoch))
	}
	rows, err := store.LedgerSince(ctx, ses.ID, 0, 0)
	require.NoError(b, err)
	var at int64
	for _, e := range rows {
		if e.ForkPoint {
			at = e.Pos
		}
	}
	require.NotZero(b, at)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n := strconv.Itoa(i)
		_, err := store.ForkSession(ctx, domain.ForkCmd{Content: owner, From: ses.ID, At: at, NewID: "care.f" + n,
			AgentIDs: map[string]string{root.ID: "care.f" + n + "root"}, By: "op"}, now)
		if err != nil {
			b.Fatalf("fork: %v", err)
		}
	}
}
