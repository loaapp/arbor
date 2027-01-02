package arbor

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
	outmod "github.com/loaapp/arbor/module/outbound"
)

// A push's artifact update names a file by a url to the node's download route (the node's public
// url in front when it has one), never its bytes: the formatter reads no blob.
func TestAnA2APushNamesAFileByUrl(t *testing.T) {
	c := outmod.Cursor{App: "shop", Session: "s1", Actor: "task-1", Format: "a2a"}
	art := domain.Entry{Fields: map[string]string{
		domain.StreamFieldKind: a2a.KindArtifact,
		domain.StreamFieldPayload: `{"artifact":{"artifactId":"report","parts":[],"files":[{"ref":"art_aa","name":"my report.csv","mime":"text/csv","bytes":8}]},"lastChunk":true,
		  "attachments":[{"ref":"art_aa","name":"my report.csv","mime":"text/csv","bytes":8}]}`,
	}}
	for base, want := range map[string]string{
		"https://node.test/": "https://node.test/v1/apps/shop/sessions/s1/artifacts/art_aa?name=my+report.csv",
		"":                   "/v1/apps/shop/sessions/s1/artifacts/art_aa?name=my+report.csv",
	} {
		body, deliver, _ := a2aPushBodyAt(base, c, art)
		require.True(t, deliver)
		var ev struct {
			ArtifactUpdate struct {
				Artifact struct {
					Parts []map[string]any `json:"parts"`
				} `json:"artifact"`
			} `json:"artifactUpdate"`
		}
		require.NoError(t, json.Unmarshal(body, &ev))
		assert.Equal(t, []map[string]any{{"url": want, "filename": "my report.csv", "mediaType": "text/csv"}}, ev.ArtifactUpdate.Artifact.Parts)
		assert.NotContains(t, string(body), `"raw"`)
	}
}
