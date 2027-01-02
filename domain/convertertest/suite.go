package convertertest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Harness is one converter under test and the files the suite offers it.
type Harness struct {
	// Converter is the converter under test.
	Converter domain.AttachmentConverter
	// Count is how many calls Converter has had (nil: not counted).
	Count func() int
	// Mime, Data are a file it converts, and Text what the converted text
	// holds.
	Mime string
	Data []byte
	Text string
	// Down makes the converter fail every call until it is called with
	// false (nil: it cannot fail).
	Down func(bool)
}

// Run runs the contract suite against a converter built by make.
func Run(t *testing.T, make func(t *testing.T) Harness) {
	t.Helper()
	probe := make(t)
	groups := map[string]func(*testing.T, Harness){
		"NameIsStable":        testName,
		"ConvertsToText":      testToText,
		"ReadsByRange":        testRange,
		"AResultOverTheBound": testOverBound,
		"AFailingSourceRead":  testSourceFails,
		"DoneContext":         testDone,
		"ATooShortBound":      testShortBound,
	}
	if probe.Down != nil {
		groups["FailsWhenDown"] = testDown
	}
	for name, fn := range groups {
		t.Run(name, func(t *testing.T) { fn(t, make(t)) })
	}
}

// source is the file as a converter is handed it: a ranged read over bytes.
func source(h Harness, reads *int) domain.AttachmentConvertSource {
	data := h.Data
	return domain.AttachmentConvertSource{Ref: "art_x", Mime: h.Mime, Name: "f", Bytes: int64(len(data)),
		ReadRange: func(_ context.Context, off, n int64) (domain.ArtifactRange, error) {
			if off < 0 || n < 0 {
				return domain.ArtifactRange{}, domain.Invalid("bad range")
			}
			if reads != nil {
				*reads++
			}
			return domain.ArtifactRange{Data: domain.SliceRange(data, off, n), Total: int64(len(data))}, nil
		}}
}

var textWant = domain.AttachmentConvertWant{Kind: domain.ConvertToText, MaxBytes: 1 << 20}

func testName(t *testing.T, h Harness) {
	assert.NotEmpty(t, h.Converter.Name())
	assert.Equal(t, h.Converter.Name(), h.Converter.Name())
}

func testToText(t *testing.T, h Harness) {
	text, err := domain.RunAttachmentConverter(context.Background(), h.Converter, source(h, nil), textWant)
	require.NoError(t, err)
	assert.Contains(t, text, h.Text)
	if h.Count != nil {
		assert.Equal(t, 1, h.Count(), "one call for one (ref, want)")
	}
}

// The converter reads through the ranged read, and never asks for more than
// the bound and a byte.
func testRange(t *testing.T, h Harness) {
	reads := 0
	src := source(h, &reads)
	inner := src.ReadRange
	src.ReadRange = func(ctx context.Context, off, n int64) (domain.ArtifactRange, error) {
		assert.LessOrEqual(t, n, textWant.MaxBytes+1, "a converter asks for no more than the bound and a byte")
		return inner(ctx, off, n)
	}
	_, err := domain.RunAttachmentConverter(context.Background(), h.Converter, src, textWant)
	require.NoError(t, err)
	assert.Positive(t, reads, "the file is read through the ranged read")
}

// A result over the bound is refused (limit.attachment_convert), by the
// converter or by the node.
func testOverBound(t *testing.T, h Harness) {
	want := domain.AttachmentConvertWant{Kind: domain.ConvertToText, MaxBytes: int64(len(h.Data)) / 2}
	_, err := domain.RunAttachmentConverter(context.Background(), h.Converter, source(h, nil), want)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeConvertTooLarge), "a result over the bound is refused: %v", err)
}

// A ranged read that fails is the converter's error and never a result.
func testSourceFails(t *testing.T, h Harness) {
	src := source(h, nil)
	src.ReadRange = func(context.Context, int64, int64) (domain.ArtifactRange, error) {
		return domain.ArtifactRange{}, domain.Unavailable("the store is down", nil)
	}
	_, err := domain.RunAttachmentConverter(context.Background(), h.Converter, src, textWant)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "a store that fails reads unavailable: %v", err)
}

// A done context is refused as unavailable.
func testDone(t *testing.T, h Harness) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := domain.RunAttachmentConverter(ctx, h.Converter, source(h, nil), textWant)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
}

// A bound of no bytes is refused whatever the file is.
func testShortBound(t *testing.T, h Harness) {
	_, err := domain.RunAttachmentConverter(context.Background(), h.Converter, source(h, nil), domain.AttachmentConvertWant{Kind: domain.ConvertToText})
	require.Error(t, err)
}

func testDown(t *testing.T, h Harness) {
	h.Down(true)
	_, err := domain.RunAttachmentConverter(context.Background(), h.Converter, source(h, nil), textWant)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	h.Down(false)
	text, err := domain.RunAttachmentConverter(context.Background(), h.Converter, source(h, nil), textWant)
	require.NoError(t, err)
	assert.Contains(t, text, h.Text)
}
