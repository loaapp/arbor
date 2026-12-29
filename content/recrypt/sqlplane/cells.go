package sqlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// A cell is a sealed text found in a column: where in the column's JSON it
// is (path, array indexes dropped: "" for the whole text, "$enc",
// "successor.params", "[].name") and the text itself.
type cell struct {
	path string
	text string
}

// found is what a column's text holds that a recrypt cares about: the sealed
// texts, and the clear string leaves that may name a ref.
type found struct {
	sealed []cell
	clear  []string
}

// scan reads a column's text: a bare sealed text, a JSON document with
// sealed texts as string values anywhere in it, or a bare clear string (a
// ref).
func scan(text string) found {
	t := strings.TrimSpace(text)
	var f found
	if t == "" {
		return f
	}
	if domain.IsSealed(t) {
		f.sealed = append(f.sealed, cell{path: "", text: t})
		return f
	}
	var v any
	if err := json.Unmarshal([]byte(t), &v); err != nil {
		f.clear = append(f.clear, t)
		return f
	}
	walk(v, "", &f)
	return f
}

func walk(v any, path string, f *found) {
	switch x := v.(type) {
	case string:
		if domain.IsSealed(x) {
			f.sealed = append(f.sealed, cell{path: path, text: x})
		} else if x != "" {
			f.clear = append(f.clear, x)
		}
	case map[string]any:
		for k, e := range x {
			p := k
			if path != "" {
				p = path + "." + k
			}
			walk(e, p, f)
		}
	case []any:
		for _, e := range x {
			walk(e, path+"[]", f)
		}
	}
}

// ---- tokens: the refs and digests that name a blob -----------------------------------------

const tokenHex = 64

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f'
}

// tokens finds the names of blobs in b: "art_" and 64 hex digits, or 64 hex
// digits alone (a state's digest), neither inside a longer run of letters,
// digits or underscores. Each is returned with its span.
func tokens(b []byte) [][2]int {
	var out [][2]int
	for i := 0; i+tokenHex <= len(b); {
		if !isHex(b[i]) {
			i++
			continue
		}
		j := i
		for j < len(b) && isHex(b[j]) {
			j++
		}
		// the run of hex digits [i, j)
		if j-i == tokenHex {
			start := i
			if start >= 4 && string(b[start-4:start]) == "art_" {
				start -= 4
			}
			if boundary(b, start-1) && boundary(b, j) {
				out = append(out, [2]int{start, j})
			}
		}
		i = j
	}
	return out
}

// boundary is whether the byte at i is not part of an identifier (a position
// outside b is a boundary).
func boundary(b []byte, i int) bool {
	if i < 0 || i >= len(b) {
		return true
	}
	c := b[i]
	return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_')
}

// rename is b with every token f gives a new spelling replaced; changed says
// whether any was.
func rename(b []byte, f func(tok string) (string, error)) ([]byte, bool, error) {
	spans := tokens(b)
	if len(spans) == 0 {
		return b, false, nil
	}
	var out bytes.Buffer
	last, changed := 0, false
	for _, s := range spans {
		tok := string(b[s[0]:s[1]])
		n, err := f(tok)
		if err != nil {
			return nil, false, err
		}
		if n == "" || n == tok {
			continue
		}
		out.Write(b[last:s[0]])
		out.WriteString(n)
		last = s[1]
		changed = true
	}
	if !changed {
		return b, false, nil
	}
	out.Write(b[last:])
	return out.Bytes(), true, nil
}

// refsOf is a function that renames a token through the engine's follower of
// refs, looking in homes.
func refsOf(ctx context.Context, env *domain.RecryptEnv, homes []string) func(string) (string, error) {
	return func(tok string) (string, error) {
		if env.Refs == nil || len(homes) == 0 {
			return "", nil
		}
		return env.Refs.NewToken(ctx, homes, tok)
	}
}
