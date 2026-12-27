//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/content/kernel"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// BenchmarkCommitStepSealed is content/kernel's BenchmarkCommitStep on
// Postgres: a message in, a claim, a step carrying a 2 KiB result, 1 KiB of
// state, a projection, a note and a 1 KiB send, the release; with the content
// plain (the identity codec) against sealed (the built-in cipher over the
// fake key source). The cost of sealing on the hottest write, beside a real
// round trip.
func BenchmarkCommitStepSealed(b *testing.B) {
	for _, mode := range []string{"plain", "sealed"} {
		b.Run(mode, func(b *testing.B) {
			pool := integtest.NewPool(b, adminURL)
			s, err := postgres.NewCoordinationStore(context.Background(), pool)
			require.NoError(b, err)
			clock := ciphertest.NewClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
			var store domain.CoordinationStore = kernel.Wrap(s)
			if mode == "sealed" {
				store = kernel.Seal(s, cipher.New(ciphertest.NewFake(clock), clock))
			}
			benchPostgresCommit(b, store)
		})
	}
}

func benchPostgresCommit(b *testing.B, store domain.CoordinationStore) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	owner := domain.ContentOwner{App: "care", Partition: "ashfall"}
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
		var seqs []int64
		for _, m := range c.Due {
			seqs = append(seqs, m.Seq)
		}
		if err := store.CommitStep(ctx, domain.StepCommit{SessionID: ses.ID, Content: owner, AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
			Out: domain.Step{Recorded: result, Notes: note, State: state, Projection: projection, Status: domain.AgentRunning, Consumed: seqs, Done: true,
				Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: send}}}}, now); err != nil {
			b.Fatalf("commit: %v", err)
		}
		if err := store.ReleaseLease(ctx, root.ID, c.Agent.Epoch); err != nil {
			b.Fatalf("release: %v", err)
		}
	}
}
