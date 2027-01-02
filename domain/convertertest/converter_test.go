package convertertest_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/convertertest"
)

func TestMemoryHoldsTheContract(t *testing.T) {
	convertertest.Run(t, func(t *testing.T) convertertest.Harness {
		m := convertertest.NewMemory("memory", nil)
		return convertertest.Harness{Converter: m, Count: m.Count, Down: m.SetDown,
			Mime: "application/x-ndjson", Data: []byte(`{"a":1}` + "\n" + `{"a":2}` + "\n"), Text: `{"a":2}`}
	})
}

func TestTheBuiltInTextInlinerHoldsTheContract(t *testing.T) {
	convertertest.Run(t, func(t *testing.T) convertertest.Harness {
		return convertertest.Harness{Converter: domain.TextInliner{},
			Mime: "application/x-ndjson", Data: []byte(`{"a":1}` + "\n" + `{"a":2}` + "\n"), Text: `{"a":2}`}
	})
}

func src(data []byte, mime string) domain.AttachmentConvertSource {
	return domain.AttachmentConvertSource{Ref: "art_x", Mime: mime, Name: "f", Bytes: int64(len(data)),
		ReadRange: func(_ context.Context, off, n int64) (domain.ArtifactRange, error) {
			return domain.ArtifactRange{Data: domain.SliceRange(data, off, n), Total: int64(len(data))}, nil
		}}
}

// The text inliner takes text, not bytes that are not UTF-8.
func TestTheInlinerRefusesWhatIsNotText(t *testing.T) {
	_, err := domain.RunAttachmentConverter(context.Background(), domain.TextInliner{}, src([]byte("ok \xff\xfe broken"), "application/x-ndjson"),
		domain.AttachmentConvertWant{Kind: domain.ConvertToText, MaxBytes: 1 << 10})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeConverterInvalid), "%v", err)
}

// It reads at most the bound and a byte of a file far over it.
func TestTheInlinerReadsNoMoreThanTheBound(t *testing.T) {
	big := []byte(strings.Repeat("abcdefghij", 10_000))
	asked := int64(0)
	s := src(big, "text/plain")
	inner := s.ReadRange
	s.ReadRange = func(ctx context.Context, off, n int64) (domain.ArtifactRange, error) {
		asked += n
		return inner(ctx, off, n)
	}
	_, err := domain.RunAttachmentConverter(context.Background(), domain.TextInliner{}, s, domain.AttachmentConvertWant{Kind: domain.ConvertToText, MaxBytes: 100})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeConvertTooLarge))
	assert.LessOrEqual(t, asked, int64(101))
}

// A converter asked for something other than text is refused.
func TestTheInlinerAnswersOnlyText(t *testing.T) {
	_, err := domain.RunAttachmentConverter(context.Background(), domain.TextInliner{}, src([]byte("x"), "text/plain"), domain.AttachmentConvertWant{Kind: "image/jpeg", MaxBytes: 1 << 10})
	require.Error(t, err)
}

// The node checks what a converter answers, whatever the converter is.
func TestTheNodeChecksAConvertersAnswer(t *testing.T) {
	want := domain.AttachmentConvertWant{Kind: domain.ConvertToText, MaxBytes: 10}
	text := func(s string) domain.Part { return domain.Part{Type: domain.PartInputText, Text: s} }
	cases := []struct {
		name  string
		parts []domain.Part
		code  string
		text  string
	}{
		{"one part", []domain.Part{text("hello")}, "", "hello"},
		{"parts join in order", []domain.Part{text("ab"), text("cd")}, "", "ab\n\ncd"},
		{"no parts", nil, domain.CodeConverterInvalid, ""},
		{"an empty part", []domain.Part{text("  ")}, domain.CodeConverterInvalid, ""},
		{"an image where text was asked", []domain.Part{{Type: domain.PartInputImage}}, domain.CodeConverterInvalid, ""},
		{"over the bound", []domain.Part{text("0123456789"), text("x")}, domain.CodeConvertTooLarge, ""},
		{"exactly the bound", []domain.Part{text("0123456789")}, "", "0123456789"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := domain.ConvertedText(c.parts, want)
			if c.code != "" {
				require.Error(t, err)
				assert.True(t, domain.HasCode(err, c.code), "%v", err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.text, got)
		})
	}
	// a converter that ignores the bound is held to it
	big := convertertest.NewMemory("big", func(string) string { return strings.Repeat("z", 50) })
	_, err := domain.RunAttachmentConverter(context.Background(), big, src([]byte("x"), "text/plain"), want)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeConvertTooLarge), "%v", err)
}

// The first converter whose match fits wins; the shipped chain is the text
// inliner for the text types the loop does not read itself.
func TestTheChainPicksTheFirstMatch(t *testing.T) {
	a, b := convertertest.NewMemory("a", nil), convertertest.NewMemory("b", nil)
	chain := domain.AttachmentConverters{
		{Match: domain.MatchMimes("application/vnd.ms-excel", "application/x-ndjson"), Converter: a},
		{Match: domain.MatchMimes("application/*"), Converter: b},
	}
	c, ok := chain.For("application/x-ndjson")
	require.True(t, ok)
	assert.Equal(t, "a", c.Name())
	c, ok = chain.For("Application/Zip; charset=x")
	require.True(t, ok)
	assert.Equal(t, "b", c.Name())
	_, ok = chain.For("image/png")
	assert.False(t, ok)
	assert.Equal(t, []string{"a", "b"}, chain.Names())

	def := domain.DefaultAttachmentConverters()
	c, ok = def.For("application/x-ndjson")
	require.True(t, ok)
	assert.Equal(t, "builtin:text", c.Name())
	for _, none := range []string{"application/zip", "application/msword", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "audio/mpeg"} {
		_, ok = def.For(none)
		assert.False(t, ok, "no office, archive or audio converter ships: %s", none)
	}
}
