package vecindex

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Options are the chunker's sizes, in tokens counted as four characters a
// token (the provider's own tokenizer is not ours to run;
// docs/2026-12-26-design-embeddings.md §3.2).
type Options struct {
	// MaxTokens is the size past which a section is split (512).
	MaxTokens int
	// TargetTokens is the size a piece of a split section is packed to (400).
	TargetTokens int
	// OverlapTokens is how far back a piece reaches into the one before it (50).
	OverlapTokens int
	// MinTokens is the size under which a section is joined to the next of
	// the same parent (64).
	MinTokens int
}

// DefaultOptions are §3.2's sizes. A zero field of an Options given to
// Cut is filled from them (OverlapTokens: a negative value is no overlap).
func DefaultOptions() Options {
	return Options{MaxTokens: 512, TargetTokens: 400, OverlapTokens: 50, MinTokens: 64}
}

func (o Options) filled() Options {
	d := DefaultOptions()
	if o.MaxTokens <= 0 {
		o.MaxTokens = d.MaxTokens
	}
	if o.TargetTokens <= 0 {
		o.TargetTokens = d.TargetTokens
	}
	if o.OverlapTokens < 0 {
		o.OverlapTokens = 0
	} else if o.OverlapTokens == 0 {
		o.OverlapTokens = d.OverlapTokens
	}
	if o.MinTokens <= 0 {
		o.MinTokens = d.MinTokens
	}
	o.TargetTokens = min(o.TargetTokens, o.MaxTokens)
	o.OverlapTokens = min(o.OverlapTokens, o.TargetTokens/4)
	return o
}

// Tokens is the size of s in tokens: four characters (runes) a token,
// rounded up.
func Tokens(s string) int { return (utf8.RuneCountInString(s) + 3) / 4 }

// Chunk is what is embedded and what a hit returns: a run of one source
// file's text under the heading path it came from. Body is always the source's
// own bytes, text[Start:End], so a snippet can be cut from the source at read
// time (docs/2026-12-26-design-embeddings.md §6: a chunk row holds offsets,
// not text).
type Chunk struct {
	Path string
	// Heading is the heading path of the section the chunk begins in,
	// outermost first, joined by " > "; "" before the first heading.
	Heading string
	// No is the chunk's number in its file, from 0.
	No int
	// Text is what the embedder is given: the heading path, a line break, the
	// body ("Combat > Initiative\n..."); the body alone when there is no
	// heading.
	Text string
	// Body is the source's text the chunk covers.
	Body       string
	Start, End int // byte offsets of Body in the source
	// Tokens is the size of Text.
	Tokens int
}

// ContentHash is the hash a chunk is kept under so that a re-embed is skipped
// when neither its text nor the model changed: SHA-256 of the text and the
// model id, hex.
func ContentHash(text, model string) string {
	h := sha256.New()
	h.Write([]byte(text))
	h.Write([]byte{0})
	h.Write([]byte(model))
	return hex.EncodeToString(h.Sum(nil))
}

var (
	atxHeading = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?[ \t]*#*[ \t]*$`)
	fenceLine  = regexp.MustCompile("^ {0,3}(```|~~~)")
	blankLines = regexp.MustCompile(`\n(?:[ \t]*\r?\n)+`)
)

// section is one run of a file's text under one heading: the text up to the
// next heading of any level, the heading's own line excluded (textindex's
// Body). start and end are byte offsets.
type section struct {
	heading, parent string
	start, end      int
}

// Cut cuts one file's text into chunks (docs/2026-12-26-design-embeddings.md
// §3.2). A path ending in .md is cut at its ATX headings (a heading inside a
// fenced block is text); any other text is one section. Then:
//
//   - a section whose body is under MinTokens is joined to the next section
//     of the same parent (the same heading path but for the last title), for as
//     long as it stays short and the joined text stays within MaxTokens;
//   - a section over MaxTokens is split at paragraph breaks into pieces of
//     about TargetTokens, a paragraph longer than that at a sentence end or a
//     space; each piece after the first begins OverlapTokens back into the
//     piece before it, at a word; a last piece under MinTokens is joined to
//     the one before it when the two fit MaxTokens;
//   - every chunk keeps its section's heading path and embeds it first.
//
// A section with no text under its heading makes no chunk of its own. The
// result is a function of the text and the options alone.
func Cut(path, text string, opt Options) []Chunk {
	opt = opt.filled()
	secs := sections(path, text)
	// trim each body to its text, and drop the empty ones
	kept := secs[:0]
	for _, s := range secs {
		s.start, s.end = trim(text, s.start, s.end)
		if s.start < s.end {
			kept = append(kept, s)
		}
	}
	// join short sections to the next of the same parent
	var joined []section
	for i := 0; i < len(kept); {
		cur := kept[i]
		i++
		for Tokens(text[cur.start:cur.end]) < opt.MinTokens && i < len(kept) &&
			kept[i].parent == cur.parent && Tokens(text[cur.start:kept[i].end]) <= opt.MaxTokens {
			cur.end = kept[i].end
			i++
		}
		joined = append(joined, cur)
	}
	var out []Chunk
	for _, s := range joined {
		for _, r := range pieces(text, s.start, s.end, opt) {
			body := text[r[0]:r[1]]
			t := body
			if s.heading != "" {
				t = s.heading + "\n" + body
			}
			out = append(out, Chunk{Path: path, Heading: s.heading, No: len(out), Text: t, Body: body, Start: r[0], End: r[1], Tokens: Tokens(t)})
		}
	}
	return out
}

// sections cuts text at its headings; see Chunk.
func sections(path, text string) []section {
	if !strings.HasSuffix(path, ".md") {
		return []section{{start: 0, end: len(text)}}
	}
	type mark struct {
		off, end, level int // the heading line's bytes, its level
		title           string
	}
	var heads []mark
	fence, off := "", 0
	for _, ln := range strings.SplitAfter(text, "\n") {
		trimmed := strings.TrimRight(ln, "\r\n")
		next := off + len(ln)
		if m := fenceLine.FindStringSubmatch(trimmed); m != nil {
			switch fence {
			case "":
				fence = m[1]
			case m[1]:
				fence = ""
			}
		} else if fence == "" {
			if m := atxHeading.FindStringSubmatch(trimmed); m != nil {
				heads = append(heads, mark{off: off, end: next, level: len(m[1]), title: strings.TrimSpace(m[2])})
			}
		}
		off = next
	}
	var out []section
	first := len(text)
	if len(heads) > 0 {
		first = heads[0].off
	}
	out = append(out, section{start: 0, end: first})
	var stack []mark
	for i, h := range heads {
		for len(stack) > 0 && stack[len(stack)-1].level >= h.level {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, h)
		titles := make([]string, len(stack))
		for j, s := range stack {
			titles[j] = s.title
		}
		end := len(text)
		if i+1 < len(heads) {
			end = heads[i+1].off
		}
		out = append(out, section{heading: strings.Join(titles, " > "), parent: strings.Join(titles[:len(titles)-1], " > "), start: h.end, end: end})
	}
	return out
}

// trim narrows [s, e) past the white space at either end.
func trim(text string, s, e int) (int, int) {
	for s < e {
		r, n := utf8.DecodeRuneInString(text[s:e])
		if !unicode.IsSpace(r) {
			break
		}
		s += n
	}
	for e > s {
		r, n := utf8.DecodeLastRuneInString(text[s:e])
		if !unicode.IsSpace(r) {
			break
		}
		e -= n
	}
	return s, e
}

// pieces is [s, e) as one range when it fits MaxTokens, else as the packed,
// overlapping pieces of a split section.
func pieces(text string, s, e int, opt Options) [][2]int {
	if Tokens(text[s:e]) <= opt.MaxTokens {
		return [][2]int{{s, e}}
	}
	// units: paragraphs, and a paragraph that is itself too long cut at sentences
	var units [][2]int
	at := s
	emit := func(a, b int) {
		a, b = trim(text, a, b)
		if a == b {
			return
		}
		units = append(units, cutLong(text, a, b, opt)...)
	}
	for _, m := range blankLines.FindAllStringIndex(text[s:e], -1) {
		emit(at, s+m[0])
		at = s + m[1]
	}
	emit(at, e)
	// pack units into pieces of about TargetTokens
	var ps [][2]int
	cur := units[0]
	for _, u := range units[1:] {
		if Tokens(text[cur[0]:u[1]]) <= opt.TargetTokens {
			cur[1] = u[1]
			continue
		}
		ps = append(ps, cur)
		cur = u
	}
	ps = append(ps, cur)
	// a small last piece joins the one before it when both fit
	if n := len(ps); n > 1 && Tokens(text[ps[n-1][0]:ps[n-1][1]]) < opt.MinTokens &&
		Tokens(text[ps[n-2][0]:ps[n-1][1]]) <= opt.MaxTokens {
		ps[n-2][1] = ps[n-1][1]
		ps = ps[:n-1]
	}
	// each piece after the first reaches back into the one before it, at a word
	want := opt.OverlapTokens * 4
	out := make([][2]int, len(ps))
	copy(out, ps)
	for i := 1; i < len(ps) && want > 0; i++ {
		prev := ps[i-1]
		if utf8.RuneCountInString(text[prev[0]:prev[1]]) < 2*want {
			continue
		}
		cut := prev[1]
		for n := 0; n < want; n++ {
			_, w := utf8.DecodeLastRuneInString(text[prev[0]:cut])
			cut -= w
		}
		// to the start of a word: forward over the rest of a word cut in two, then the space
		if r, _ := utf8.DecodeLastRuneInString(text[:cut]); !unicode.IsSpace(r) {
			for cut < ps[i][0] {
				r, w := utf8.DecodeRuneInString(text[cut:])
				if unicode.IsSpace(r) {
					break
				}
				cut += w
			}
		}
		for cut < ps[i][0] {
			r, w := utf8.DecodeRuneInString(text[cut:])
			if !unicode.IsSpace(r) {
				break
			}
			cut += w
		}
		if cut < ps[i][0] {
			out[i][0] = cut
		}
	}
	return out
}

// cutLong is [s, e) as one range when it fits TargetTokens, else cut at the
// last sentence end in the window's second half, else at its last space, else
// in the middle of a word.
func cutLong(text string, s, e int, opt Options) [][2]int {
	var out [][2]int
	window := opt.TargetTokens * 4
	for Tokens(text[s:e]) > opt.TargetTokens {
		end := s
		for n := 0; n < window; n++ {
			_, w := utf8.DecodeRuneInString(text[end:e])
			end += w
		}
		mid := s + (end-s)/2
		cut, soft := -1, -1
		for i := end - 1; i > mid; i-- {
			if !utf8.RuneStart(text[i]) {
				continue
			}
			r, _ := utf8.DecodeRuneInString(text[i:])
			if !unicode.IsSpace(r) {
				continue
			}
			if soft < 0 {
				soft = i
			}
			if p := text[i-1]; p == '.' || p == '!' || p == '?' || p == '\n' {
				cut = i
				break
			}
		}
		if cut < 0 {
			cut = soft
		}
		if cut < 0 {
			cut = end
		}
		a, b := trim(text, s, cut)
		if a < b {
			out = append(out, [2]int{a, b})
		}
		s, _ = trim(text, cut, e)
	}
	if s < e {
		out = append(out, [2]int{s, e})
	}
	return out
}
