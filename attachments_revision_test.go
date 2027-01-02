package arbor_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/convertertest"
	"github.com/loaapp/arbor/usecase"
)

// The revision check on a booted node (docs/2026-12-26-design-attachments.md
// §4, D12): an operator's publish is refused for an agent that accepts a PDF
// where the app's model (Chat Completions) carries no files, with the agent
// and the type in the details, and passes on a model that carries them. A plugged
// converter does not change it (the loop does not convert images or PDFs yet).

const pdfDeskApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You read what people send.' })
  .accepts({ types: ['application/pdf'] })
  .wake('chat');

export default bundle({ app: 'pdfdesk', roots: [desk], session: { exposed: [desk] } });
`

func publishOn(t *testing.T, api string, opts ...arbor.Option) error {
	t.Helper()
	n := arbortest.New(t, arbortest.WithArborOptions(opts...))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(pdfDeskApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}},
		Model: &domain.ModelConfig{Model: "m", API: api, BaseURL: "http://models.example/v1"}})
	op := domain.WithIdentity(n.Ctx, domain.ServiceIdentity("operator"))
	_, err := n.App.PublishRevision.Do(op, usecase.PublishRevisionCmd{App: app, Strict: true})
	return err
}

func TestTheOperatorsPublishRefusesADeclarationTheModelCannotTake(t *testing.T) {
	err := publishOn(t, "chat")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	var found bool
	for _, d := range de.Details {
		if d.Field == "agents.desk.accepts.types[0]" {
			found = true
			assert.Equal(t, domain.DetailModelCannotTake, d.Code)
			assert.Contains(t, d.Message, "application/pdf")
			assert.Contains(t, d.Message, `"desk"`)
		}
	}
	assert.True(t, found, "%v", de.Details)

	assert.NoError(t, publishOn(t, "anthropic"), "a model that carries files")
	// the loop asks a converter only for types it does not carry as image or
	// file parts, so one plugged for a PDF does not make the declaration
	// deployable on a model that cannot take it
	err = publishOn(t, "chat", arbor.WithAttachmentConverter(domain.MatchMimes("application/pdf"), convertertest.NewMemory("pdf2text", func(s string) string { return s })))
	require.Error(t, err)
	assert.Contains(t, detailsOf(err), "converter for application/pdf is not used yet")
}
