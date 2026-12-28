package usecase_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A post to a partition's address addressed the partition, not a session
// (issue 49): a session that closes naming a successor between the
// partition's lookup and the post's insert does not refuse it. The post
// goes on to the successor, once, under its key and message id; where the
// successor is not owed yet, the refusal is retryable.

// closingAfterLookup runs closeIt once, the first time the partition's
// post resolves a session: the session closes between the lookup and the
// insert.
type closingAfterLookup struct {
	callers usecase.Callers
	closeIt func(sessionID string)
	once    sync.Once
}

func (c *closingAfterLookup) Session(ctx context.Context, sessionID string) (domain.Caller, error) {
	got, err := c.callers.Session(ctx, sessionID)
	c.once.Do(func() { c.closeIt(sessionID) })
	return got, err
}

func handoverPost(e *env, closeIt func(string)) usecase.PostToPartition {
	post := e.partitionPost()
	post.Successors = e.successors()
	post.Callers = &closingAfterLookup{callers: usecase.Callers{Coord: e.coord}, closeIt: closeIt}
	return post
}

var handoverEnd = `{"status":"succeeded","successor":{"params":{"mood":"next"}}}`

func TestPostToPartition_AClosedSessionHandsTheKeyedPostToItsSuccessor(t *testing.T) {
	e := newModeEnv(t, "one", "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	first, err := e.partitionPost().Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "hello"}`)})
	require.NoError(t, err)
	e.clock.Advance(time.Minute)

	post := handoverPost(e, func(sid string) { endWith(t, e, sid, handoverEnd) })
	cmd := usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "mid-handover"}`), Key: "k-1"}
	res, err := post.Do(as(pat), cmd)
	require.NoError(t, err, "the post addressed the partition, which is not closing")
	assert.NotEqual(t, first.Session.ID, res.Session.ID)
	assert.Equal(t, first.Session.ID, res.Session.Predecessor, "it landed in the successor")
	assert.Equal(t, []string{"mid-handover"}, userMessages(t, e, res.Session.ID))
	assert.Equal(t, []string{"hello"}, userMessages(t, e, first.Session.ID), "nothing landed in the closed session")

	// the same keyed post again is the same message: answered once
	again, err := e.partitionPost().Do(as(pat), cmd)
	require.NoError(t, err)
	assert.Equal(t, res.Session.ID, again.Session.ID)
	assert.Equal(t, res.Posted.Seq, again.Posted.Seq)
	assert.Equal(t, []string{"mid-handover"}, userMessages(t, e, res.Session.ID))
}

func TestPostToPartition_AnActorClosingUnderThePostIsRetryableAtThePartition(t *testing.T) {
	e := newModeEnv(t, "one", "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	first, err := e.partitionPost().Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "hello"}`)})
	require.NoError(t, err)
	e.clock.Advance(time.Minute)

	// the root has committed its closing, naming a successor that is not
	// owed yet: the partition's address has nowhere to go this instant
	post := handoverPost(e, func(sid string) { endingWith(t, e, sid, handoverEnd, false) })
	cmd := usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "mid-handover"}`), Key: "k-2"}
	_, err = post.Do(as(pat), cmd)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeSessionClosing), "%v", err)
	assert.True(t, domain.IsRetryable(err), "a post to the partition's address is retried: %v", err)
	assert.Empty(t, userMessages(t, e, first.Session.ID)[1:], "nothing landed")

	// the close finishes; the retry lands in the successor, once
	endWith(t, e, first.Session.ID, handoverEnd)
	retry := e.partitionPost()
	retry.Successors = e.successors()
	res, err := retry.Do(as(pat), cmd)
	require.NoError(t, err)
	assert.Equal(t, first.Session.ID, res.Session.Predecessor)
	assert.Equal(t, []string{"mid-handover"}, userMessages(t, e, res.Session.ID))
}

func TestPostToPartition_APostToTheClosingSessionByIdIsStillRefused(t *testing.T) {
	e := newModeEnv(t, "one", "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	first, err := e.partitionPost().Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "hello"}`)})
	require.NoError(t, err)
	endingWith(t, e, first.Session.ID, handoverEnd, false)
	c, err := usecase.Callers{Coord: e.coord}.Session(as(pat), first.Session.ID)
	require.NoError(t, err)
	_, err = e.post.Do(as(pat), c, usecase.PostMessageCmd{AgentID: first.Session.EntryAgent, Payload: json.RawMessage(`{"text": "old"}`)})
	require.True(t, domain.HasCode(err, domain.CodeSessionClosing), "%v", err)
	assert.False(t, domain.IsRetryable(err))
}
