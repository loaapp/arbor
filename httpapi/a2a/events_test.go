package a2a_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/httpapi/a2a"
)

// The task behavior's entries are the stream's events: a status update
// (final at a terminal state), an artifact update; anything else is no
// event of the protocol's.
func TestTheStreamEventsOfATask(t *testing.T) {
	at := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	ev, final, ok := a2a.EventOf("a2a.status", json.RawMessage(`{"state":"input-required","message":{"parts":[{"text":"Where?"}]},"final":false}`), "t1", "c1", at, nil)
	assert.True(t, ok)
	assert.False(t, final)
	raw, _ := json.Marshal(ev)
	assert.JSONEq(t, `{"statusUpdate":{"taskId":"t1","contextId":"c1","status":{"state":"TASK_STATE_INPUT_REQUIRED","timestamp":"2026-11-07T12:00:00Z",
	  "message":{"messageId":"t1:status","contextId":"c1","taskId":"t1","role":"ROLE_AGENT","parts":[{"text":"Where?"}]}}}}`, string(raw))
	_, final, _ = a2a.EventOf("a2a.status", json.RawMessage(`{"state":"completed","final":true}`), "t1", "c1", at, nil)
	assert.True(t, final)

	ev, final, ok = a2a.EventOf("a2a.artifact", json.RawMessage(`{"artifact":{"artifactId":"r","kind":"receipt","ref":"receipt/r@1","parts":[{"text":"x"}]},"append":false,"lastChunk":true}`), "t1", "c1", at, nil)
	assert.True(t, ok)
	assert.False(t, final)
	raw, _ = json.Marshal(ev)
	assert.JSONEq(t, `{"artifactUpdate":{"taskId":"t1","contextId":"c1","artifact":{"artifactId":"r","parts":[{"text":"x"}],"metadata":{"arbor.kind":"receipt","arbor.ref":"receipt/r@1"}},"lastChunk":true}}`, string(raw))

	for _, k := range []string{"reply", "a2a.cancel_refused", "status"} {
		_, _, ok := a2a.EventOf(k, json.RawMessage(`{}`), "t1", "c1", at, nil)
		assert.False(t, ok, k)
	}
}

// An artifact entry that names files is an artifact update whose parts are those files, each
// made by the function the edge hands in (raw bytes or a url); with none handed in the files are
// left out, never guessed. A reply's or a status entry's attachments are the edge's.
func TestTheStreamEventOfAnArtifactWithFiles(t *testing.T) {
	at := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	payload := json.RawMessage(`{"artifact":{"artifactId":"report","name":"report","parts":[],"files":[{"ref":"art_aa","name":"report.csv","mime":"text/csv","bytes":8}]},
	  "append":false,"lastChunk":true,"attachments":[{"ref":"art_aa","name":"report.csv","mime":"text/csv","bytes":8}]}`)
	files := func(f a2a.File) a2a.Part {
		u := "https://node.test/x/" + f.Ref
		return a2a.Part{URL: &u, Filename: f.Name, MediaType: f.Mime}
	}
	ev, _, ok := a2a.EventOf("a2a.artifact", payload, "t1", "c1", at, files)
	require.True(t, ok)
	raw, _ := json.Marshal(ev)
	assert.JSONEq(t, `{"artifactUpdate":{"taskId":"t1","contextId":"c1","artifact":{"artifactId":"report","name":"report",
	  "parts":[{"url":"https://node.test/x/art_aa","filename":"report.csv","mediaType":"text/csv"}]},"lastChunk":true}}`, string(raw))

	ev, _, ok = a2a.EventOf("a2a.artifact", payload, "t1", "c1", at, nil)
	require.True(t, ok)
	raw, _ = json.Marshal(ev)
	assert.JSONEq(t, `{"artifactUpdate":{"taskId":"t1","contextId":"c1","artifact":{"artifactId":"report","name":"report","parts":[]},"lastChunk":true}}`, string(raw))
}
