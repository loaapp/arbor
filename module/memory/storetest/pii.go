package storetest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	mem "github.com/loaapp/arbor/module/memory"
)

// PIIStores is what RunPII runs on: the module's store through its sealing
// codec with a PII detector that flags email addresses, and the store
// beneath the codec (what is at rest).
type PIIStores struct {
	Sealed mem.Store
	Raw    mem.Store
}

const (
	piiKey   = "ann@example.com"
	piiOther = "bob@example.org"
)

// RunPII is the contract of a flagged note key (docs/2026-12-26-design-
// content-encryption.md §14A, wave C11): the store keys the note by the
// key's digest form, finds and replaces it by it, and the key is sealed
// beside the note's description; no row beneath the codec holds the text.
func RunPII(t *testing.T, open func(t *testing.T) PIIStores) {
	for name, fn := range map[string]func(*testing.T, PIIStores){
		"a flagged key is stored as its digest and read back":         piiRoundTrip,
		"a flagged key is one note: a second write replaces it":       piiReplace,
		"a flagged key is listed, filtered by key and deleted":        piiListDelete,
		"a flagged key is told apart by app, session and by its text": piiApart,
		"a clear key stays clear":                                     piiClear,
		"a fork's copy of a flagged note keeps its key":               piiCopy,
	} {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

func piiCall(id string) mem.Call {
	return mem.Call{App: "app", Session: "s1", By: "a1", ID: id, At: T0}
}

// piiDescription is long enough that its appearing in a sealed value by chance
// is negligible (a 3-letter word did appear in random ciphertext once).
const piiDescription = "who the person is, as the user told it"

func piiRef(key string) mem.Ref {
	return mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: key}
}

// noText fails when a row beneath the codec says the key's text.
func (p PIIStores) noText(t *testing.T, texts ...string) {
	t.Helper()
	notes, err := p.Raw.List(context.Background(), mem.Filter{App: "app", Sessions: []string{"s1", "s2"}, AllPartitions: true, AppWide: true})
	require.NoError(t, err)
	for _, n := range notes {
		b, _ := json.Marshal(n)
		for _, x := range texts {
			assert.NotContains(t, string(b), x)
		}
	}
}

func piiRoundTrip(t *testing.T, p PIIStores) {
	ctx := context.Background()
	r, err := p.Sealed.Put(ctx, mem.Write{Ref: piiRef(piiKey), Description: piiDescription, Text: "likes tea", Call: piiCall("c1")})
	require.NoError(t, err)
	assert.Equal(t, piiKey, r.Key, "the writer is handed the key it gave")
	assert.True(t, r.Written)
	assert.EqualValues(t, 1, r.Version)

	got, ok, err := p.Sealed.Get(ctx, piiRef(piiKey))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, piiKey, got.Key)
	assert.Equal(t, piiDescription, got.Description)
	assert.Equal(t, "likes tea", got.Text)

	raw, err := p.Raw.List(ctx, mem.Filter{App: "app", Sessions: []string{"s1"}})
	require.NoError(t, err)
	require.Len(t, raw, 1)
	assert.True(t, domain.IsPIIForm(raw[0].Key), "the unique key is the digest form: %q", raw[0].Key)
	// The sealed form is random base64url, so a short plaintext can appear in it
	// by chance (three letters did, in CI); a description this long cannot.
	assert.NotContains(t, raw[0].Description, piiDescription, "the description is sealed")
	assert.NotEqual(t, piiDescription, raw[0].Description, "the description is sealed")
	p.noText(t, piiKey)

	miss, ok, err := p.Sealed.Get(ctx, piiRef(piiOther))
	require.NoError(t, err)
	assert.False(t, ok, "%v", miss)
}

func piiReplace(t *testing.T, p PIIStores) {
	ctx := context.Background()
	_, err := p.Sealed.Put(ctx, mem.Write{Ref: piiRef(piiKey), Text: "one", Call: piiCall("c1")})
	require.NoError(t, err)
	r, err := p.Sealed.Put(ctx, mem.Write{Ref: piiRef(piiKey), Text: "two", Call: piiCall("c2")})
	require.NoError(t, err)
	assert.EqualValues(t, 2, r.Version, "the same text is the same key")
	same, err := p.Sealed.Put(ctx, mem.Write{Ref: piiRef(piiKey), Text: "two", Call: piiCall("c3")})
	require.NoError(t, err)
	assert.True(t, same.Unchanged, "a write of what the note says stores nothing")
	// a call applied is answered again with its first result and its key
	again, err := p.Sealed.Put(ctx, mem.Write{Ref: piiRef(piiKey), Text: "three", Call: piiCall("c2")})
	require.NoError(t, err)
	assert.EqualValues(t, 2, again.Version)
	assert.Equal(t, piiKey, again.Key)
	list, err := p.Sealed.List(ctx, mem.Filter{App: "app", Sessions: []string{"s1"}})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "two", list[0].Text)
	p.noText(t, piiKey)
}

func piiListDelete(t *testing.T, p PIIStores) {
	ctx := context.Background()
	_, err := p.Sealed.Put(ctx, mem.Write{Ref: piiRef(piiKey), Text: "a", Call: piiCall("c1")})
	require.NoError(t, err)
	_, err = p.Sealed.Put(ctx, mem.Write{Ref: piiRef("plain"), Text: "b", Call: piiCall("c2")})
	require.NoError(t, err)
	byKey, err := p.Sealed.List(ctx, mem.Filter{App: "app", Sessions: []string{"s1"}, Key: piiKey})
	require.NoError(t, err)
	require.Len(t, byKey, 1, "the key filter finds the note by its digest")
	assert.Equal(t, piiKey, byKey[0].Key)
	all, err := p.Sealed.List(ctx, mem.Filter{App: "app", Sessions: []string{"s1"}})
	require.NoError(t, err)
	keys := map[string]bool{}
	for _, n := range all {
		keys[n.Key] = true
	}
	assert.Equal(t, map[string]bool{piiKey: true, "plain": true}, keys)

	d, err := p.Sealed.Delete(ctx, piiRef(piiKey), piiCall("c3"))
	require.NoError(t, err)
	assert.True(t, d.Deleted)
	assert.Equal(t, piiKey, d.Key)
	_, ok, err := p.Sealed.Get(ctx, piiRef(piiKey))
	require.NoError(t, err)
	assert.False(t, ok)
	p.noText(t, piiKey)
}

func piiApart(t *testing.T, p PIIStores) {
	ctx := context.Background()
	for i, w := range []mem.Write{
		{Ref: piiRef(piiKey), Text: "s1", Call: piiCall("c1")},
		{Ref: mem.Ref{App: "app", Session: "s2", Among: mem.AmongAll, Key: piiKey}, Text: "s2", Call: mem.Call{App: "app", Session: "s2", By: "a1", ID: "c1", At: T0}},
		{Ref: piiRef(piiOther), Text: "other", Call: piiCall("c4")},
	} {
		_, err := p.Sealed.Put(ctx, w)
		require.NoError(t, err, i)
	}
	a, _, err := p.Sealed.Get(ctx, piiRef(piiKey))
	require.NoError(t, err)
	b, _, err := p.Sealed.Get(ctx, mem.Ref{App: "app", Session: "s2", Among: mem.AmongAll, Key: piiKey})
	require.NoError(t, err)
	c, _, err := p.Sealed.Get(ctx, piiRef(piiOther))
	require.NoError(t, err)
	assert.Equal(t, []string{"s1", "s2", "other"}, []string{a.Text, b.Text, c.Text})
	p.noText(t, piiKey, piiOther)
}

func piiClear(t *testing.T, p PIIStores) {
	ctx := context.Background()
	_, err := p.Sealed.Put(ctx, mem.Write{Ref: piiRef("pet"), Description: "d", Text: "cat", Call: piiCall("c1")})
	require.NoError(t, err)
	raw, ok, err := p.Raw.Get(ctx, piiRef("pet"))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "pet", raw.Key)
	got, ok, err := p.Sealed.Get(ctx, piiRef("pet"))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "d", got.Description, "no envelope on a clear key")
}

func piiCopy(t *testing.T, p PIIStores) {
	ctx := context.Background()
	_, err := p.Sealed.Put(ctx, mem.Write{Ref: piiRef(piiKey), Description: piiDescription, Text: "likes tea", Call: piiCall("c1")})
	require.NoError(t, err)
	require.NoError(t, p.Sealed.CopySession(ctx, "app", "s1", "s2", nil, time.Time{}))
	got, ok, err := p.Sealed.Get(ctx, mem.Ref{App: "app", Session: "s2", Among: mem.AmongAll, Key: piiKey})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, piiKey, got.Key)
	assert.Equal(t, piiDescription, got.Description)
	p.noText(t, piiKey)
}
