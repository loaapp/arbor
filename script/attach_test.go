package script_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
)

// ctx.attach and an outbox entry's attachments (docs/2026-12-26-design-
// attachments.md §8): an actor stores a file it produced (or names a blob of
// the session) and offers it to the session's participants; the entry it
// emits names the offered blobs, with their type and size from the store.

const attachApp = `import { actor, agent, bundle } from '@arbor/sdk';

const maker = actor('maker', { state: {} }).receive(async (ctx, batch) => {
  const text = (batch[0].body as { text: string }).text;
  if (text === 'report') {
    const csv = await ctx.attach('a,b\n1,2\n', { name: 'report.csv', mime: 'text/csv' });
    const png = await ctx.attach(new Uint8Array([137, 80, 78, 71, 1, 2, 3]), { name: '../chart.png', mime: 'image/png' });
    ctx.emit('reply', { text: 'here you are' }, { attachments: [csv, png] });
  } else if (text === 'by ref') {
    const a = await ctx.attach({ ref: batch[0].body.ref as string }, { name: 'mine.txt' });
    ctx.emit('file', {}, { attachments: [a] });
  } else if (text === 'not offered') {
    ctx.emit('reply', { text: 'x' }, { attachments: [{ ref: batch[0].body.ref as string, name: 'x.txt', mime: 'text/plain', bytes: 1 }] });
  } else if (text === 'clash') {
    const a = await ctx.attach('x', { name: 'x.txt', mime: 'text/plain' });
    ctx.emit('reply', { text: 'x', attachments: [] }, { attachments: [a] });
  } else if (text === 'no name') {
    await ctx.attach('x', { name: '', mime: 'text/plain' });
  } else if (text === 'no mime') {
    await ctx.attach(new Uint8Array([1]), { name: 'x.bin' });
  }
});

const desk = agent('desk', { instructions: 'help' }).hooks({
  afterTurn: async (ctx) => {
    const file = await ctx.attach('the answer', { name: 'answer.txt' });
    ctx.emit('reply', { text: 'see the file' }, { attachments: [file] });
  },
});

export default bundle({ app: 'attach', roots: [maker, desk], session: { exposed: [maker, desk] } });
`

type attachFixture struct {
	app   *script.App
	blobs *memory.ArtifactStore
	ses   domain.Session
	row   domain.Agent
}

func newAttachFixture(t *testing.T) attachFixture {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(attachApp), 0o644))
	blobs := memory.NewArtifactStore()
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Artifacts: blobs, Loop: &fakeLoop{result: script.LoopResult{Reply: ""}}})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: buildtest.SDK(t)})
	require.NoError(t, err, "%v", res.Diagnostics)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "attach", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	return attachFixture{app: app, blobs: blobs,
		ses: domain.Session{ID: "s1", Definition: domain.Definition{App: "attach", Release: "1.0.0"}, Status: domain.SessionRunning},
		row: domain.Agent{ID: "maker-1", SessionID: "s1", DefinitionURN: "attach:maker:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 1}}
}

func (f attachFixture) turn(t *testing.T, body string) (domain.Step, error) {
	t.Helper()
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: f.ses, Agent: f.row, Batch: []domain.Message{msg(1, domain.KindUserMsg, body)}})
	require.NoError(t, err)
	return turn.Step(context.Background(), nil)
}

func TestAnActorOffersWhatItMadeAndItsEntryNamesIt(t *testing.T) {
	f := newAttachFixture(t)
	out, err := f.turn(t, `{"text":"report"}`)
	require.NoError(t, err)

	require.Len(t, out.Send, 1)
	assert.Equal(t, domain.ToOutside, out.Send[0].To)
	assert.Equal(t, "reply", out.Send[0].Type)
	var body struct {
		Text        string `json:"text"`
		Attachments []struct {
			Ref   string `json:"ref"`
			Name  string `json:"name"`
			Mime  string `json:"mime"`
			Bytes int64  `json:"bytes"`
		} `json:"attachments"`
	}
	require.NoError(t, json.Unmarshal(out.Send[0].Body, &body), string(out.Send[0].Body))
	assert.Equal(t, "here you are", body.Text)
	require.Len(t, body.Attachments, 2)
	assert.Equal(t, domain.ArtifactRef([]byte("a,b\n1,2\n")), body.Attachments[0].Ref)
	assert.Equal(t, "report.csv", body.Attachments[0].Name)
	assert.Equal(t, "text/csv", body.Attachments[0].Mime)
	assert.EqualValues(t, 8, body.Attachments[0].Bytes)
	assert.Equal(t, "chart.png", body.Attachments[1].Name, "a name is a file's, never a path")
	assert.Equal(t, "image/png", body.Attachments[1].Mime)
	assert.EqualValues(t, 7, body.Attachments[1].Bytes)

	for _, a := range body.Attachments {
		rec, err := f.blobs.Stat(context.Background(), "s1", a.Ref)
		require.NoError(t, err, "the blob is the session's")
		assert.True(t, rec.Offered, "offered: a participant may read it")
		assert.Equal(t, "maker-1", rec.CreatedBy, "made by the actor")
	}
}

func TestAnActorOffersABlobOfTheSessionByItsRef(t *testing.T) {
	f := newAttachFixture(t)
	made, err := f.blobs.Put(context.Background(), "s1", "text/plain", []byte("made by a tool"), "some-tool", t0)
	require.NoError(t, err)
	out, err := f.turn(t, `{"text":"by ref","ref":"`+made.Ref+`"}`)
	require.NoError(t, err)
	require.Len(t, out.Send, 1)
	assert.Equal(t, "file", out.Send[0].Type)
	assert.JSONEq(t, `{"attachments":[{"ref":"`+made.Ref+`","name":"mine.txt","mime":"text/plain","bytes":14}]}`, string(out.Send[0].Body))
	rec, err := f.blobs.Stat(context.Background(), "s1", made.Ref)
	require.NoError(t, err)
	assert.True(t, rec.Offered)
	assert.Equal(t, "some-tool", rec.CreatedBy, "an offer changes no record but the flag")

	_, err = f.turn(t, `{"text":"by ref","ref":"art_`+strings.Repeat("0", 64)+`"}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not_found", "a ref the session does not hold is not offered")
}

func TestAnEntryNamesOnlyBlobsTheActorOffered(t *testing.T) {
	f := newAttachFixture(t)
	hidden, err := f.blobs.Put(context.Background(), "s1", "text/plain", []byte("scratch"), "maker-1", t0)
	require.NoError(t, err)
	_, err = f.turn(t, `{"text":"not offered","ref":"`+hidden.Ref+`"}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ctx.attach", "the refusal says how to offer it")
	rec, err := f.blobs.Stat(context.Background(), "s1", hidden.Ref)
	require.NoError(t, err)
	assert.False(t, rec.Offered, "an entry that names a blob does not offer it")

	_, err = f.turn(t, `{"text":"clash"}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "attachments", "the body already has its own attachments")
}

func TestAttachRefusesWhatItCannotStore(t *testing.T) {
	f := newAttachFixture(t)
	_, err := f.turn(t, `{"text":"no name"}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name")
	_, err = f.turn(t, `{"text":"no mime"}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mime")
	list, err := f.blobs.List(context.Background(), "s1")
	require.NoError(t, err)
	assert.Empty(t, list, "a refused attach stored nothing")
}

func TestAnAgentsHookOffersAndEmitsToo(t *testing.T) {
	f := newAttachFixture(t)
	row := domain.Agent{ID: "desk-1", SessionID: "s1", DefinitionURN: "attach:desk:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 1}
	turn, err := f.app.Receive(context.Background(), domain.Activation{Session: f.ses, Agent: row, Batch: []domain.Message{say(1, "hi")}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	var found bool
	for _, s := range out.Send {
		if s.Type != "reply" {
			continue
		}
		found = true
		ref := domain.ArtifactRef([]byte("the answer"))
		assert.JSONEq(t, `{"text":"see the file","attachments":[{"ref":"`+ref+`","name":"answer.txt","mime":"text/plain","bytes":10}]}`, string(s.Body))
		rec, err := f.blobs.Stat(context.Background(), "s1", ref)
		require.NoError(t, err)
		assert.True(t, rec.Offered)
		assert.Equal(t, "desk-1", rec.CreatedBy)
	}
	assert.True(t, found, "the hook's reply is on the outbox")
}
