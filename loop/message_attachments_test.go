package loop_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// A user message that carries attachments (payload.attachments) reaches the
// model as its text then one line per attachment: the person's filename,
// the blob's mime and size, its ref, the description where it has one and the
// turn it arrived in (the index entry, A2); a
// ref the store no longer has says it is unavailable rather than failing the
// turn.
func TestUserMessageAttachmentsRenderOneLineEach(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	ctx := context.Background()
	brief, err := arts.Put(ctx, h.ses.ID, "text/markdown", []byte("# The brief\nTwo sources."), "u1", t0)
	require.NoError(t, err)
	require.NoError(t, arts.SetDescription(ctx, h.ses.ID, brief.Ref, "the morning brief"))
	photo, err := arts.Put(ctx, h.ses.ID, "image/png", []byte{1, 2, 3}, "u1", t0)
	require.NoError(t, err)

	h.gw.plan = []reply{{text: "read it"}}
	payload := `{"text":"what does this say?","attachments":[{"ref":"` + brief.Ref + `","name":"brief.md"},{"ref":"` + photo.Ref + `","name":"photo.png","mime":"image/png"},{"ref":"art_gone","name":"gone.txt"}]}`
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, payload)})))

	items := h.gw.requests()[0].Items
	require.Len(t, items, 1)
	require.NotEmpty(t, items[0].Content.Parts)
	want := "what does this say?\n" +
		"[attachment brief.md: text/markdown, 24 bytes, ref " + brief.Ref + `, "the morning brief", turn 3]` + "\n" +
		"[attachment photo.png: image/png, 3 bytes, ref " + photo.Ref + ", turn 3]\n" +
		"[attachment gone.txt: unavailable, ref art_gone]"
	assert.Equal(t, want, items[0].Content.Parts[0].Text, "the text part is the message and its index lines")
}
