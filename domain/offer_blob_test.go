package domain_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// OfferBlob is the one path an offer takes (the script host's ctx.attach of a
// ref, the agent's attach tool): a file of the agent's making is offered, and
// a participant's upload, another session's blob and the platform's own
// records are refused in words.
func TestOfferBlobOffersWhatTheSessionHoldsAndRefusesTheRest(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	arts := memory.NewArtifactStore()
	s := domain.Session{ID: "s1", Participants: []domain.Participant{{ID: "p1", Subject: "ana", Role: "user", Audience: "player"}}}

	made, err := arts.Put(ctx, "s1", "text/csv", []byte("a,b\n"), "agent-1", at)
	require.NoError(t, err)
	off, err := domain.OfferBlob(ctx, arts, s, made.Ref, "../report.csv")
	require.NoError(t, err)
	assert.Equal(t, domain.OfferedAttachment{Ref: made.Ref, Name: "report.csv", Mime: "text/csv", Bytes: 4}, off)
	rec, err := arts.Stat(ctx, "s1", made.Ref)
	require.NoError(t, err)
	assert.True(t, rec.Offered)

	upload, err := arts.Put(ctx, "s1", "image/png", []byte("png"), "ana", at)
	require.NoError(t, err)
	_, err = domain.OfferBlob(ctx, arts, s, upload.Ref, "mine.png")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAttachments), "%v", err)
	assert.Contains(t, err.Error(), "uploaded by a participant")
	rec, _ = arts.Stat(ctx, "s1", upload.Ref)
	assert.False(t, rec.Offered, "a refused offer offers nothing")

	exch, err := arts.Put(ctx, "s1", domain.ExchangeMIME, []byte("{}"), "agent-1", at)
	require.NoError(t, err)
	_, err = domain.OfferBlob(ctx, arts, s, exch.Ref, "x.json")
	assert.True(t, domain.HasCode(err, domain.CodeAttachments), "%v", err)

	foreign, err := arts.Put(ctx, "s2", "text/plain", []byte("other"), "agent-2", at)
	require.NoError(t, err)
	_, err = domain.OfferBlob(ctx, arts, s, foreign.Ref, "x.txt")
	assert.True(t, domain.HasCode(err, "not_found"), "another session's blob is not found here: %v", err)

	_, err = domain.OfferBlob(ctx, arts, s, made.Ref, "   ")
	assert.True(t, domain.HasCode(err, domain.CodeAttachments), "a name is required: %v", err)
}
