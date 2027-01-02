package domain_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

var (
	pngBytes  = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 16)...)
	jpegBytes = append([]byte("\xff\xd8\xff\xe0"), make([]byte, 16)...)
	gifBytes  = append([]byte("GIF89a"), make([]byte, 16)...)
	webpBytes = append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 16)...)
	pdfBytes  = []byte("%PDF-1.7\n1 0 obj\n")
)

// The upload's sniff: the declared type must not contradict the bytes.
func TestSniffAttachment(t *testing.T) {
	cases := []struct {
		name     string
		declared string
		data     []byte
		want     string
		refused  bool
	}{
		{"png", "image/png", pngBytes, "image/png", false},
		{"jpeg", "image/jpeg", jpegBytes, "image/jpeg", false},
		{"gif", "image/gif", gifBytes, "image/gif", false},
		{"webp", "image/webp", webpBytes, "image/webp", false},
		{"pdf", "application/pdf", pdfBytes, "application/pdf", false},
		{"params are dropped and the case folded", "IMAGE/PNG; name=x", pngBytes, "image/png", false},
		{"text", "text/plain", []byte("hello\n"), "text/plain", false},
		{"csv is text under its own type", "text/csv", []byte("a,b\n1,2\n"), "text/csv", false},
		{"markdown", "text/markdown", []byte("# Title\n"), "text/markdown", false},
		{"json", "application/json", []byte(`{"a":1}`), "application/json", false},
		{"a png declared as jpeg", "image/jpeg", pngBytes, "", true},
		{"a png declared as text", "text/plain", pngBytes, "", true},
		{"a pdf declared as png", "image/png", pdfBytes, "", true},
		{"text declared as png", "image/png", []byte("not an image"), "", true},
		{"text declared as pdf", "application/pdf", []byte("plain"), "", true},
		{"json that is not json", "application/json", []byte("{nope"), "", true},
		{"unknown binary under a type nothing contradicts", "application/zip", []byte("PK\x03\x04\x00\x00"), "application/zip", false},
		{"a declared type that is not a media type", "not a type", []byte("x"), "", true},
		{"empty", "", []byte("x"), "", true},
	}
	for _, c := range cases {
		got, err := domain.SniffAttachment(c.declared, c.data)
		if c.refused {
			require.Error(t, err, c.name)
			assert.True(t, domain.HasCode(err, domain.CodeAttachmentType), "%s: %v", c.name, err)
			continue
		}
		require.NoError(t, err, c.name)
		assert.Equal(t, c.want, got, c.name)
	}
}

func TestMimeMatches(t *testing.T) {
	assert.True(t, domain.MimeMatches([]string{"image/*"}, "image/png"))
	assert.True(t, domain.MimeMatches([]string{"application/pdf", "image/*"}, "application/pdf"))
	assert.False(t, domain.MimeMatches([]string{"image/*"}, "application/pdf"))
	assert.False(t, domain.MimeMatches(nil, "image/png"))
	assert.False(t, domain.MimeMatches([]string{"image/png"}, "image/jpeg"))
	assert.True(t, domain.MimeMatches([]string{"text/plain"}, "TEXT/PLAIN; charset=utf-8"))
}

func TestTheDefaultCeilingKeepsSVGAndHTMLOut(t *testing.T) {
	ceiling := domain.DefaultAttachmentTypes()
	for _, in := range []string{"image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf", "text/plain", "text/markdown", "text/csv", "application/json"} {
		assert.True(t, domain.MimeMatches(ceiling, in), in)
	}
	for _, out := range []string{"image/svg+xml", "text/html", "application/zip", "audio/mpeg", "application/vnd.ms-excel"} {
		assert.False(t, domain.MimeMatches(ceiling, out), out)
	}
}

func TestAttachmentsOfAPayload(t *testing.T) {
	list, err := domain.AttachmentsOf(json.RawMessage(`{"text":"hi"}`))
	require.NoError(t, err)
	assert.Empty(t, list)
	list, err = domain.AttachmentsOf(json.RawMessage(`{"text":"hi","attachments":null}`))
	require.NoError(t, err)
	assert.Empty(t, list)

	list, err = domain.AttachmentsOf(json.RawMessage(`{"attachments":[{"ref":"art_1","name":"../../etc/pa\u0000ss.png","mime":"image/PNG"}]}`))
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, domain.Attachment{Ref: "art_1", Name: "pass.png", Mime: "image/png"}, list[0], "a name is a filename: no path, no control characters")

	bad := map[string]string{
		"not a list":                            `{"attachments":"art_1"}`,
		"refs as strings":                       `{"attachments":["art_1"]}`,
		"no ref":                                `{"attachments":[{"name":"a.png"}]}`,
		"no name":                               `{"attachments":[{"ref":"art_1"}]}`,
		"a name that is nothing after cleaning": `{"attachments":[{"ref":"art_1","name":"dir/"}]}`,
		"an unknown field":                      `{"attachments":[{"ref":"art_1","name":"a","path":"/x"}]}`,
		"a bad mime":                            `{"attachments":[{"ref":"art_1","name":"a","mime":"nope"}]}`,
	}
	for name, raw := range bad {
		_, err := domain.AttachmentsOf(json.RawMessage(raw))
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
		var fields []string
		for _, d := range domain.As(err).Details {
			fields = append(fields, d.Field)
		}
		require.NotEmpty(t, fields, name)
		assert.True(t, strings.HasPrefix(fields[0], "payload.attachments"), "%s: %v", name, fields)
	}
}

func TestANameIsCutAt255BytesOnARuneBoundary(t *testing.T) {
	long := strings.Repeat("é", 200) + ".png" // 2 bytes a rune
	raw, _ := json.Marshal(map[string]any{"attachments": []map[string]string{{"ref": "art_1", "name": long}}})
	list, err := domain.AttachmentsOf(raw)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(list[0].Name), 255)
	assert.True(t, strings.HasPrefix(list[0].Name, "éé"))
}

func manifestWith(t *testing.T, accepts string) error {
	t.Helper()
	_, err := domain.ParseManifest(json.RawMessage(`{"app":"demo","roots":["r"],"session":{"exposed":["r"]},"agents":{"r":{"modules":{},"accepts":` + accepts + `}}}`))
	return err
}

func TestAcceptsDeclaration(t *testing.T) {
	if err := manifestWith(t, `{"types":["image/*","application/pdf"],"max_bytes":1048576,"max_count":5}`); err != nil {
		t.Fatalf("%v %+v", err, domain.As(err).Details)
	}
	require.NoError(t, manifestWith(t, `{"types":["text/plain"]}`))

	m, err := domain.ParseManifest(json.RawMessage(`{"app":"demo","roots":["r"],"session":{"exposed":["r"]},"agents":{"r":{"modules":{},"accepts":{"types":["image/*"],"max_bytes":9,"max_count":2}}}}`))
	require.NoError(t, err)
	assert.Equal(t, &domain.AcceptsDecl{Types: []string{"image/*"}, MaxBytes: 9, MaxCount: 2}, m.Agents["r"].Accepts)

	for name, a := range map[string]string{
		"no types":                `{}`,
		"a blank type":            `{"types":[""]}`,
		"not a media type":        `{"types":["image"]}`,
		"a wildcard subtype only": `{"types":["*/png"]}`,
		"everything":              `{"types":["*/*"]}`,
		"upper case":              `{"types":["Image/PNG"]}`,
		"a type twice":            `{"types":["image/png","image/png"]}`,
		"a negative size":         `{"types":["image/png"],"max_bytes":-1}`,
		"a negative count":        `{"types":["image/png"],"max_count":-1}`,
		"more than 32":            `{"types":["image/png"],"max_count":33}`,
	} {
		err := manifestWith(t, a)
		require.Error(t, err, name)
		assert.Contains(t, domain.As(err).Details[0].Field, "agents.r.accepts", name)
	}
}

func TestTheAttachmentSettings(t *testing.T) {
	var none *domain.AttachmentSettings
	assert.Equal(t, domain.DefaultAttachmentTypes(), none.TypesOrDefault())
	assert.EqualValues(t, 256<<20, none.SessionBytesOrDefault())
	set := &domain.AttachmentSettings{Types: []string{"image/png"}, SessionBytes: 1024}
	assert.Equal(t, []string{"image/png"}, set.TypesOrDefault())
	assert.EqualValues(t, 1024, set.SessionBytesOrDefault())

	s := goodSettings()
	s.Attachments = &domain.AttachmentSettings{Types: []string{"image/png", "application/*"}}
	require.NoError(t, domain.ValidateSettingsShape(s))
	s.Attachments = &domain.AttachmentSettings{Types: []string{"nope"}, SessionBytes: -1}
	err := domain.ValidateSettingsShape(s)
	require.Error(t, err)
	var fields []string
	for _, d := range domain.As(err).Details {
		fields = append(fields, d.Field)
	}
	assert.Contains(t, fields, "attachments.types[0]")
	assert.Contains(t, fields, "attachments.session_bytes")

	var round domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"name":"rpg","attachments":{"types":["image/png"],"session_bytes":5}}`), &round))
	require.NotNil(t, round.Attachments)
	assert.Equal(t, []string{"image/png"}, round.Attachments.Types)
	assert.EqualValues(t, 5, round.Attachments.SessionBytes)
}

// The plug points' keys: a scan failure policy, the bound and the deadline of
// a conversion, each with the default when unset and a check on write.
func TestTheAttachmentPlugPointSettings(t *testing.T) {
	var none *domain.AttachmentSettings
	assert.Equal(t, domain.ScanFailClosed, none.ScanFailOrDefault())
	assert.EqualValues(t, 1<<20, none.ConvertBytesOrDefault())
	assert.Equal(t, 30*time.Second, none.ConvertTimeoutOrDefault())
	set := &domain.AttachmentSettings{ScanFail: domain.ScanFailOpen, ConvertBytes: 4096, ConvertTimeout: domain.Duration(5 * time.Second)}
	assert.Equal(t, domain.ScanFailOpen, set.ScanFailOrDefault())
	assert.EqualValues(t, 4096, set.ConvertBytesOrDefault())
	assert.Equal(t, 5*time.Second, set.ConvertTimeoutOrDefault())

	s := goodSettings()
	s.Attachments = &domain.AttachmentSettings{ScanFail: "open", ConvertBytes: 10, ConvertTimeout: domain.Duration(time.Second)}
	require.NoError(t, domain.ValidateSettingsShape(s))
	s.Attachments = &domain.AttachmentSettings{ScanFail: "shrug", ConvertBytes: -1, ConvertTimeout: domain.Duration(-time.Second)}
	err := domain.ValidateSettingsShape(s)
	require.Error(t, err)
	var fields []string
	for _, d := range domain.As(err).Details {
		fields = append(fields, d.Field)
	}
	assert.Contains(t, fields, "attachments.scan_fail")
	assert.Contains(t, fields, "attachments.convert_bytes")
	assert.Contains(t, fields, "attachments.convert_timeout")

	var round domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"name":"rpg","attachments":{"scan_fail":"open","convert_bytes":7,"convert_timeout":"2s"}}`), &round))
	assert.Equal(t, domain.ScanFailOpen, round.Attachments.ScanFail)
	assert.EqualValues(t, 7, round.Attachments.ConvertBytes)
	assert.Equal(t, 2*time.Second, round.Attachments.ConvertTimeoutOrDefault())
}
