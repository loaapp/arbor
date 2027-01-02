package vecindex_test

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"
	"unicode"

	"github.com/loaapp/arbor/vecindex"
)

var update = flag.Bool("update", false, "rewrite the chunker's golden files")

// words is n words of filler, each "w<i>" so a piece's place in it can be read.
func words(from, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "w%d", from+i)
	}
	return b.String()
}

// para is a paragraph of about tok tokens (four characters a token).
func para(tag string, tok int) string {
	var b strings.Builder
	for i := 0; b.Len() < tok*4; i++ {
		fmt.Fprintf(&b, "%s%d ", tag, i)
	}
	return strings.TrimSpace(b.String())
}

func TestASectionIsAChunkThatEmbedsItsHeadingPath(t *testing.T) {
	text := "# Combat\n\n" + para("a", 100) + "\n\n## Initiative\n\n" + para("b", 100) + "\n\n## Damage\n\n" + para("c", 100) + "\n"
	cs := vecindex.Cut("rules.md", text, vecindex.Options{})
	if len(cs) != 3 {
		t.Fatalf("chunks = %d: %+v", len(cs), cs)
	}
	for i, want := range []string{"Combat", "Combat > Initiative", "Combat > Damage"} {
		c := cs[i]
		if c.Heading != want || c.No != i || c.Path != "rules.md" {
			t.Errorf("chunk %d = %q no %d %q", i, c.Heading, c.No, c.Path)
		}
		if !strings.HasPrefix(c.Text, want+"\n") || c.Text != want+"\n"+c.Body {
			t.Errorf("chunk %d text is the heading path, a break, the body: %.40q", i, c.Text)
		}
		if c.Body != text[c.Start:c.End] {
			t.Errorf("chunk %d body is the source's bytes", i)
		}
		if c.Tokens != vecindex.Tokens(c.Text) {
			t.Errorf("chunk %d tokens", i)
		}
	}
}

func TestATextBeforeTheFirstHeadingHasNoHeadingLine(t *testing.T) {
	text := para("p", 100) + "\n\n# Title\n\n" + para("q", 100)
	cs := vecindex.Cut("a.md", text, vecindex.Options{})
	if len(cs) != 2 || cs[0].Heading != "" || cs[0].Text != cs[0].Body {
		t.Fatalf("%+v", cs)
	}
}

func TestAHeadingInAFencedBlockIsText(t *testing.T) {
	text := "# One\n\n" + para("a", 80) + "\n\n```\n# not a heading\n```\n\n" + para("b", 80)
	cs := vecindex.Cut("a.md", text, vecindex.Options{})
	if len(cs) != 1 || !strings.Contains(cs[0].Body, "# not a heading") {
		t.Fatalf("%+v", cs)
	}
}

func TestOnlyMarkdownIsCutAtHeadings(t *testing.T) {
	text := "# Not a heading here\n\n" + para("a", 100)
	cs := vecindex.Cut("notes.txt", text, vecindex.Options{})
	if len(cs) != 1 || cs[0].Heading != "" || !strings.HasPrefix(cs[0].Body, "# Not a heading") {
		t.Fatalf("%+v", cs)
	}
}

func TestAShortSectionIsJoinedToTheNextOfItsParent(t *testing.T) {
	text := "# Rules\n\n## Short\n\nfew words here.\n\n## Next\n\n" + para("n", 100) + "\n\n## Last\n\n" + para("l", 100)
	cs := vecindex.Cut("r.md", text, vecindex.Options{})
	if len(cs) != 2 {
		t.Fatalf("chunks = %d: %+v", len(cs), cs)
	}
	if cs[0].Heading != "Rules > Short" || !strings.Contains(cs[0].Body, "few words here.") || !strings.Contains(cs[0].Body, "## Next") || !strings.Contains(cs[0].Body, "n0 ") {
		t.Fatalf("the short section leads the chunk it is joined into: %+v", cs[0])
	}
	if cs[0].Body != text[cs[0].Start:cs[0].End] {
		t.Fatal("a joined chunk's body is one run of the source")
	}
	if cs[1].Heading != "Rules > Last" {
		t.Fatalf("second = %q", cs[1].Heading)
	}
}

func TestAShortSectionIsNotJoinedAcrossParents(t *testing.T) {
	text := "# A\n\n## A1\n\nshort a1.\n\n# B\n\n## B1\n\n" + para("b", 100)
	cs := vecindex.Cut("r.md", text, vecindex.Options{})
	if len(cs) != 2 || cs[0].Heading != "A > A1" || cs[1].Heading != "B > B1" {
		t.Fatalf("%+v", cs)
	}
	// the last short section of a parent stays alone
	if cs[0].Body != "short a1." {
		t.Fatalf("body = %q", cs[0].Body)
	}
}

func TestJoiningStopsWhereTheJoinedTextWouldPassTheMaximum(t *testing.T) {
	text := "# P\n\n## S\n\n" + para("s", 60) + "\n\n## T\n\n" + para("t", 505)
	cs := vecindex.Cut("r.md", text, vecindex.Options{})
	if len(cs) < 2 || cs[0].Heading != "P > S" || strings.Contains(cs[0].Body, "## T") {
		t.Fatalf("%+v", cs)
	}
}

func TestALongSectionIsSplitAtParagraphsWithAnOverlap(t *testing.T) {
	var ps []string
	for i := 0; i < 12; i++ {
		ps = append(ps, para(fmt.Sprintf("p%d_", i), 100)) // twelve paragraphs of 100 tokens
	}
	text := "# Long\n\n" + strings.Join(ps, "\n\n")
	opt := vecindex.DefaultOptions()
	cs := vecindex.Cut("l.md", text, opt)
	if len(cs) < 3 {
		t.Fatalf("1200 tokens under a heading is several chunks, got %d", len(cs))
	}
	for i, c := range cs {
		if c.Heading != "Long" || !strings.HasPrefix(c.Text, "Long\n") {
			t.Errorf("chunk %d lost its heading", i)
		}
		// a piece is about the target, its overlap on top of it
		if body := vecindex.Tokens(c.Body); body > opt.TargetTokens+opt.OverlapTokens+1 {
			t.Errorf("chunk %d is %d tokens of body", i, body)
		}
		if i > 0 {
			prev := cs[i-1]
			if c.Start >= prev.End {
				t.Fatalf("chunk %d starts after the one before it ends: no overlap", i)
			}
			ov := text[c.Start:prev.End]
			if n := vecindex.Tokens(ov); n < opt.OverlapTokens-2 || n > opt.OverlapTokens+2 {
				t.Errorf("overlap of chunk %d = %d tokens, want about %d", i, n, opt.OverlapTokens)
			}
			if c.Start > 0 && !unicode.IsSpace(rune(text[c.Start-1])) {
				t.Errorf("chunk %d begins in the middle of a word", i)
			}
		}
	}
	// the pieces between them cover the whole body
	if cs[0].Start != strings.Index(text, ps[0]) || cs[len(cs)-1].End != len(text) {
		t.Fatalf("coverage: first %d last %d of %d", cs[0].Start, cs[len(cs)-1].End, len(text))
	}
}

func TestAParagraphLongerThanAPieceIsCutAtASentence(t *testing.T) {
	var b strings.Builder
	for i := 0; b.Len() < 4*1500*4; i++ {
		fmt.Fprintf(&b, "Sentence number %d says something plain. ", i)
	}
	cs := vecindex.Cut("one.txt", b.String(), vecindex.Options{})
	if len(cs) < 3 {
		t.Fatalf("chunks = %d", len(cs))
	}
	for i, c := range cs[:len(cs)-1] {
		if !strings.HasSuffix(c.Body, ".") {
			t.Errorf("chunk %d ends mid-sentence: …%q", i, c.Body[len(c.Body)-20:])
		}
	}
}

func TestAWordLongerThanAPieceIsCutInTheMiddle(t *testing.T) {
	text := strings.Repeat("x", 4*1300*4)
	cs := vecindex.Cut("x.txt", text, vecindex.Options{})
	if len(cs) < 3 {
		t.Fatalf("chunks = %d", len(cs))
	}
	got := 0
	for _, c := range cs {
		if c.Tokens > 512 {
			t.Errorf("a chunk of %d tokens", c.Tokens)
		}
		got += len(c.Body)
	}
	if got < len(text) {
		t.Fatalf("lost text: %d of %d", got, len(text))
	}
}

func TestATinyLastPieceJoinsThePieceBefore(t *testing.T) {
	text := "# T\n\n" + para("a", 300) + "\n\n" + para("b", 300) + "\n\n" + para("c", 20)
	cs := vecindex.Cut("t.md", text, vecindex.Options{})
	if len(cs) != 2 || !strings.HasSuffix(cs[1].Body, para("c", 20)) {
		t.Fatalf("%d chunks: %+v", len(cs), cs)
	}
}

func TestCutIsUTF8Safe(t *testing.T) {
	text := "# Títle\n\n" + strings.Repeat("héllo wörld ünï ", 400) + "\n\n" + strings.Repeat("日本語のテキスト ", 400)
	for _, c := range vecindex.Cut("u.md", text, vecindex.Options{}) {
		if !strings.Contains(c.Text, "\n") || c.Body != text[c.Start:c.End] {
			t.Fatal("chunk body is the source slice")
		}
		for _, r := range c.Body {
			if r == 0xFFFD {
				t.Fatalf("a chunk cut a rune in two: %.30q", c.Body)
			}
		}
	}
}

func TestEmptyAndBlankTextMakeNoChunk(t *testing.T) {
	for _, s := range []string{"", "  \n\n ", "# Only a heading\n", "# A\n\n# B\n\n\n"} {
		if cs := vecindex.Cut("e.md", s, vecindex.Options{}); len(cs) != 0 {
			t.Errorf("%q made %d chunks", s, len(cs))
		}
	}
}

func TestTheSizesAreTheCallers(t *testing.T) {
	text := "# S\n\n" + para("a", 90) + "\n\n" + para("b", 90)
	small := vecindex.Cut("s.md", text, vecindex.Options{MaxTokens: 100, TargetTokens: 100, OverlapTokens: -1, MinTokens: 10})
	if len(small) != 2 || small[1].Start < small[0].End {
		t.Fatalf("a negative overlap is none: %+v", small)
	}
	if n := len(vecindex.Cut("s.md", text, vecindex.Options{})); n != 1 {
		t.Fatalf("by default 180 tokens is one chunk, got %d", n)
	}
}

func TestContentHashNamesTheTextAndTheModel(t *testing.T) {
	a := vecindex.ContentHash("text", "chat:nomic")
	if a != vecindex.ContentHash("text", "chat:nomic") || len(a) != 64 {
		t.Fatal("stable, 64 hex characters")
	}
	if a == vecindex.ContentHash("text", "chat:other") || a == vecindex.ContentHash("text2", "chat:nomic") {
		t.Fatal("a change of text or model changes the hash")
	}
	if vecindex.ContentHash("ab", "c") == vecindex.ContentHash("a", "bc") {
		t.Fatal("the text and the model are not run together")
	}
}

// genDoc is a random Markdown file: headings of every level, paragraphs of
// random size, blank runs.
func genDoc(r *rand.Rand) string {
	var b strings.Builder
	for i, n := 0, r.Intn(14); i < n; i++ {
		if r.Intn(3) > 0 {
			fmt.Fprintf(&b, "%s H%d\n\n", strings.Repeat("#", 1+r.Intn(4)), r.Intn(5))
		}
		for j, m := 0, r.Intn(5); j < m; j++ {
			b.WriteString(para(fmt.Sprintf("t%d_%d_", i, j), r.Intn(300)))
			b.WriteString(strings.Repeat("\n", 2+r.Intn(3)))
		}
	}
	return b.String()
}

func TestCutProperties(t *testing.T) {
	opt := vecindex.DefaultOptions()
	prop := func(seed int64) bool {
		text := genDoc(rand.New(rand.NewSource(seed)))
		cs := vecindex.Cut("g.md", text, opt)
		again := vecindex.Cut("g.md", text, opt)
		if len(cs) != len(again) {
			return false
		}
		covered := make([]bool, len(text))
		for i, c := range cs {
			if c != again[i] || c.No != i || c.Body != text[c.Start:c.End] || strings.TrimSpace(c.Body) == "" {
				return false
			}
			// a joined or whole section is within the maximum; a split piece is
			// a last piece joined to the one before it, and the overlap on top
			if vecindex.Tokens(c.Body) > opt.MaxTokens+opt.OverlapTokens {
				return false
			}
			if i > 0 && c.Start < cs[i-1].Start {
				return false // in source order
			}
			for k := c.Start; k < c.End; k++ {
				covered[k] = true
			}
		}
		// no text is lost: every byte that is not white space, not part of a
		// heading line, is in a chunk
		inHeading := map[int]bool{}
		off := 0
		for _, ln := range strings.SplitAfter(text, "\n") {
			if strings.HasPrefix(ln, "#") {
				for k := off; k < off+len(ln); k++ {
					inHeading[k] = true
				}
			}
			off += len(ln)
		}
		for k := range text {
			if !covered[k] && !inHeading[k] && !unicode.IsSpace(rune(text[k])) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

// The golden files: the chunks of three of the repository's documents, as a
// row each (number, heading path, byte range, tokens, the first 12 hex of the
// text's hash). The documents are copies in testdata/docs, not the live ones:
// a test that opens docs/ would re-run the slow packages on every edit of a
// document (CLAUDE.md, "Test inputs"), and a golden that moved with the
// documents would be a test of the documents. Run with -update to rewrite.
func TestChunksOfTheDocumentsAreAsTheGoldenFilesSay(t *testing.T) {
	files, err := filepath.Glob("testdata/docs/*.md")
	if err != nil || len(files) != 3 {
		t.Fatalf("fixtures: %v %v", files, err)
	}
	for _, f := range files {
		name := filepath.Base(f)
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			for _, c := range vecindex.Cut(name, string(src), vecindex.DefaultOptions()) {
				fmt.Fprintf(&b, "%d\t%s\t%d\t%d\t%d\t%s\n", c.No, c.Heading, c.Start, c.End, c.Tokens, vecindex.ContentHash(c.Text, "")[:12])
			}
			golden := filepath.Join("testdata", name+".golden")
			if *update {
				if err := os.WriteFile(golden, []byte(b.String()), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run with -update)", err)
			}
			if b.String() != string(want) {
				t.Fatalf("the chunks of %s changed; run with -update and read the diff\n got:\n%s", name, firstLines(b.String(), 8))
			}
		})
	}
}

func firstLines(s string, n int) string {
	ls := strings.SplitAfter(s, "\n")
	if len(ls) > n {
		ls = ls[:n]
	}
	return strings.Join(ls, "")
}
