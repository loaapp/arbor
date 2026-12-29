package artifact

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// The recrypt of the blob store (docs/2026-12-26-design-content-encryption.md
// wave C10): every blob of a scope's homes is sealed again under the data
// key's current version, and, when the plan replaces the digest key, named
// by the new generation's digest of its plaintext, with every token that
// names another blob (inside a JSON or gzip-JSON blob: an archive file)
// following it. The old blob stays until the sweep, which runs once every
// row naming it has followed.

// HomesOf is the blob homes a scope holds: the ids of its sessions, which the
// kernel's rows say (the root reads them).
type HomesOf func(ctx context.Context, scope domain.ScopeKey) ([]string, error)

// ModuleHomes are the homes the resource modules keep blobs in for a scope
// (HomeScopes' placement).
func ModuleHomes(scope domain.ScopeKey) []string {
	app, esc := scope.App(), url.PathEscape
	if app == "" {
		return nil
	}
	if scope.Kind() == domain.ScopePartition {
		p := scope.Holder()
		return []string{
			"artifacts~" + esc(app) + "~p~" + esc(p),
			"quality~" + esc(app) + "~p~" + esc(p) + "~prefixes",
			"coding~" + esc(app) + "~p~" + esc(p) + "~outputs",
		}
	}
	if scope.Kind() == domain.ScopeApp {
		return []string{
			"artifacts~" + esc(app) + "~app",
			"quality~" + esc(app) + "~prefixes",
			"coding~" + esc(app) + "~outputs",
		}
	}
	return nil
}

// RecryptPlane is the blob store's plane of a recrypt (domain.RecryptPlane).
type RecryptPlane struct {
	store *Store
	homes HomesOf
}

var _ domain.RecryptPlane = (*RecryptPlane)(nil)

// Recrypt is the plane over this store; it needs the store beneath to
// replace a blob's bytes in place (domain.ArtifactRewriter).
func (s *Store) Recrypt(homes HomesOf) (*RecryptPlane, error) {
	if _, ok := s.inner.(domain.ArtifactRewriter); !ok {
		return nil, domain.New(domain.CodeRecryptStore, "the blob store beneath the sealing codec cannot replace a blob in place, so a recrypt cannot re-seal under it")
	}
	return &RecryptPlane{store: s, homes: homes}, nil
}

// Name implements domain.RecryptPlane.
func (p *RecryptPlane) Name() string { return "blobs" }

// Refs is the follower of refs of one recrypt of scope: it converts a blob
// named by a token the first time the token is met.
func (p *RecryptPlane) Refs(scope domain.ScopeKey, plan domain.RecryptPlan) domain.RecryptRefs {
	return &refs{p: p, scope: scope, plan: plan, memo: map[string]string{}, busy: map[string]bool{}}
}

type cursor struct {
	H int    `json:"h"`
	R string `json:"r,omitempty"`
}

func (p *RecryptPlane) allHomes(ctx context.Context, scope domain.ScopeKey) ([]string, error) {
	hs, err := p.homes(ctx, scope)
	if err != nil {
		return nil, err
	}
	hs = append(append([]string(nil), hs...), ModuleHomes(scope)...)
	sort.Strings(hs)
	return hs, nil
}

func decode(c string) (cursor, error) {
	var cur cursor
	if c == "" {
		return cur, nil
	}
	if err := json.Unmarshal([]byte(c), &cur); err != nil || cur.H < 0 {
		return cur, domain.Invalid("the recrypt cursor is not one it gave", domain.FieldDetail("cursor", "invalid", "a cursor an earlier call gave"))
	}
	return cur, nil
}

func encode(cur cursor) string {
	b, _ := json.Marshal(cur)
	return string(b)
}

// each walks the scope's blobs from the cursor, budget at a time, calling f.
func (p *RecryptPlane) each(ctx context.Context, env *domain.RecryptEnv, c string, budget int, f func(home string, rec domain.Artifact) error) (domain.RecryptResult, error) {
	cur, err := decode(c)
	if err != nil {
		return domain.RecryptResult{}, err
	}
	homes, err := p.allHomes(ctx, env.Scope)
	if err != nil {
		return domain.RecryptResult{}, err
	}
	var out domain.RecryptResult
	for cur.H < len(homes) {
		home := homes[cur.H]
		scope, sealed, err := p.store.scopes.ScopeOf(ctx, home)
		if err != nil && !domain.HasCode(err, "not_found") {
			return out, err
		}
		if err == nil && sealed && scope == env.Scope {
			recs, err := p.store.inner.List(ctx, home)
			if err != nil {
				return out, err
			}
			sort.Slice(recs, func(i, j int) bool { return recs[i].Ref < recs[j].Ref })
			for _, rec := range recs {
				if cur.R != "" && rec.Ref <= cur.R {
					continue
				}
				if out.Read >= budget {
					out.Next = encode(cur)
					return out, nil
				}
				out.Read++
				if err := f(home, rec); err != nil {
					return out, err
				}
				cur.R = rec.Ref
			}
		}
		cur = cursor{H: cur.H + 1}
	}
	out.Done = true
	return out, nil
}

// header is a sealed stream's key id, read from its first bytes.
func streamKey(data []byte) (domain.ScopeKey, int, bool) {
	magic := "enc1" + domain.AlgStream
	if len(data) < len(magic)+2 || string(data[:len(magic)]) != magic {
		return "", 0, false
	}
	n := int(binary.BigEndian.Uint16(data[len(magic):]))
	if len(data) < len(magic)+2+n {
		return "", 0, false
	}
	return domain.ParseKeyID(string(data[len(magic)+2 : len(magic)+2+n]))
}

// plain reads a blob's plaintext, and the version it was sealed under; ok is
// false for a blob sealed under another scope (an upload under its
// uploader's key), which a recrypt of this scope leaves.
func (p *RecryptPlane) plain(ctx context.Context, home string, rec domain.Artifact, scope domain.ScopeKey) (data []byte, version int, ok bool, err error) {
	_, raw, err := p.store.inner.Get(ctx, home, rec.Ref)
	if err != nil {
		return nil, 0, false, err
	}
	ks, v, found := streamKey(raw)
	if !found || ks != scope {
		return nil, 0, false, nil
	}
	rd, err := p.store.cipher.OpenAt(ctx, scope, ClassBlob, rec.Ref, bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, 0, false, err
	}
	out := make([]byte, rd.Size())
	if n, err := rd.ReadAt(out, 0); err != nil && !(errors.Is(err, io.EOF) && n == len(out)) {
		return nil, 0, false, err
	}
	return out, v, true, nil
}

// Step implements domain.RecryptPlane.
func (p *RecryptPlane) Step(ctx context.Context, env *domain.RecryptEnv, c string, budget int) (domain.RecryptResult, error) {
	r, _ := env.Refs.(*refs)
	if r == nil {
		r = p.Refs(env.Scope, env.Plan).(*refs)
	}
	r.env = env
	changed := 0
	res, err := p.each(ctx, env, c, budget, func(home string, rec domain.Artifact) error {
		if env.Survey != nil {
			return p.survey(ctx, env, home, rec)
		}
		n, err := r.convert(ctx, home, rec.Ref)
		if err != nil {
			return err
		}
		if n.changed {
			changed++
		}
		return nil
	})
	res.Changed = changed
	return res, err
}

func (p *RecryptPlane) survey(ctx context.Context, env *domain.RecryptEnv, home string, rec domain.Artifact) error {
	data, v, ok, err := p.plain(ctx, home, rec, env.Scope)
	if err != nil {
		if domain.ContentUnreadable(err) {
			env.Survey.Unreadable++
			return nil
		}
		return err
	}
	if !ok {
		return nil
	}
	env.Survey.Versions[v]++
	if env.DigestAt == nil {
		return nil
	}
	for _, g := range env.Generations {
		d, err := env.DigestAt(ctx, data, g)
		if domain.HasCode(err, domain.CodeCipherKey) {
			continue // a generation retired
		}
		if err != nil {
			return err
		}
		if "art_"+d == rec.Ref {
			if env.Survey.Digests == nil {
				env.Survey.Digests = map[int]int64{}
			}
			env.Survey.Digests[g]++
			return nil
		}
	}
	return nil
}

// Sweep implements domain.RecryptPlane: a blob whose name is not the current
// generation's digest of what it holds (after its tokens are followed) is
// deleted, once the blob that replaces it is there.
func (p *RecryptPlane) Sweep(ctx context.Context, env *domain.RecryptEnv, c string, budget int) (domain.RecryptResult, error) {
	r, _ := env.Refs.(*refs)
	if r == nil {
		r = p.Refs(env.Scope, env.Plan).(*refs)
	}
	r.env = env
	swept := 0
	res, err := p.each(ctx, env, c, budget, func(home string, rec domain.Artifact) error {
		name, found, err := r.name(ctx, home, rec.Ref)
		if err != nil || !found || name == rec.Ref {
			return err
		}
		if _, err := p.store.inner.Stat(ctx, home, name); err != nil {
			return err // the blob that replaces it is not there: nothing is deleted
		}
		if _, err := p.store.inner.Delete(ctx, home, rec.Ref); err != nil {
			return err
		}
		swept++
		return nil
	})
	res.Swept = swept
	return res, err
}

// ---- the follower of refs --------------------------------------------------------------------

type refs struct {
	p     *RecryptPlane
	scope domain.ScopeKey
	plan  domain.RecryptPlan
	env   *domain.RecryptEnv
	mu    sync.Mutex
	memo  map[string]string // home|ref -> the ref it is named by now
	busy  map[string]bool
}

// converted is what a convert did.
type converted struct {
	ref     string
	changed bool
}

var _ domain.RecryptRefs = (*refs)(nil)

// NewToken implements domain.RecryptRefs.
func (r *refs) NewToken(ctx context.Context, homes []string, token string) (string, error) {
	if !r.plan.Replaced() {
		return "", nil
	}
	ref, prefixed := token, strings.HasPrefix(token, "art_")
	if !prefixed {
		ref = "art_" + token
	}
	seen := map[string]bool{}
	for _, home := range append(append([]string(nil), homes...), ModuleHomes(r.scope)...) {
		if seen[home] {
			continue
		}
		seen[home] = true
		name, found, err := r.name(ctx, home, ref)
		if err != nil {
			return "", err
		}
		if !found {
			continue
		}
		if name == ref {
			return "", nil
		}
		if prefixed {
			return name, nil
		}
		return strings.TrimPrefix(name, "art_"), nil
	}
	return "", nil
}

// name is the ref the blob (home, ref) is named by in the current
// generation, the new blob written when it is a new name; found is false when
// the home holds no such blob here.
func (r *refs) name(ctx context.Context, home, ref string) (string, bool, error) {
	key := home + "|" + ref
	r.mu.Lock()
	if n, ok := r.memo[key]; ok {
		r.mu.Unlock()
		return n, true, nil
	}
	if r.busy[key] {
		r.mu.Unlock()
		return "", false, domain.Internal("a blob names itself: "+ref, nil)
	}
	r.busy[key] = true
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.busy, key); r.mu.Unlock() }()

	scope, sealed, err := r.p.store.scopes.ScopeOf(ctx, home)
	if err != nil {
		if domain.HasCode(err, "not_found") || domain.HasCode(err, domain.CodeContentHome) {
			return "", false, nil
		}
		return "", false, err
	}
	if !sealed || scope != r.scope {
		return "", false, nil
	}
	rec, err := r.p.store.inner.Stat(ctx, home, ref)
	if err != nil {
		if domain.HasCode(err, "not_found") {
			return "", false, nil
		}
		return "", false, err
	}
	c, err := r.convertRec(ctx, home, rec)
	if err != nil {
		return "", false, err
	}
	return c.ref, true, nil
}

func (r *refs) convert(ctx context.Context, home, ref string) (converted, error) {
	rec, err := r.p.store.inner.Stat(ctx, home, ref)
	if err != nil {
		if domain.HasCode(err, "not_found") {
			return converted{ref: ref}, nil // deleted since it was listed
		}
		return converted{}, err
	}
	return r.convertRec(ctx, home, rec)
}

// convertRec brings the blob to the current key version and, when the plan
// re-hashes, writes it under its new name. The new name is remembered.
func (r *refs) convertRec(ctx context.Context, home string, rec domain.Artifact) (converted, error) {
	p := r.p
	data, version, ok, err := p.plain(ctx, home, rec, r.scope)
	if err != nil {
		return converted{}, err
	}
	if !ok {
		return converted{ref: rec.Ref}, nil
	}
	key := home + "|" + rec.Ref
	next, innerChanged, err := r.transform(ctx, home, rec.Mime, data)
	if err != nil {
		return converted{}, err
	}
	target := rec.Ref
	if r.plan.Replaced() {
		d, err := p.store.cipher.Digest(ctx, r.scope, next)
		if err != nil {
			return converted{}, err
		}
		target = "art_" + d
	}
	out := converted{ref: target}
	switch {
	case target != rec.Ref:
		if _, err := p.store.inner.Stat(ctx, home, target); err != nil {
			if !domain.HasCode(err, "not_found") {
				return converted{}, err
			}
			desc := rec.Description
			if desc != "" {
				if domain.IsSealed(desc) {
					b, err := p.store.cipher.Open(ctx, r.scope, descriptionClass(rec.Ref), desc)
					if err != nil {
						return converted{}, err
					}
					desc = string(b)
				}
				if desc, err = p.store.cipher.Seal(ctx, r.scope, descriptionClass(target), []byte(desc)); err != nil {
					return converted{}, err
				}
			}
			a := rec
			a.Ref, a.Description, a.Bytes = target, desc, int64(len(next))
			if _, err := p.store.store(ctx, r.scope, r.scope, a, next); err != nil {
				return converted{}, err
			}
			// a blob whose new name is already there changed nothing: the old
			// one waits for the sweep, and a verify pass must find it settled
			out.changed = true
		}
	case version != r.plan.Version || innerChanged:
		var buf bytes.Buffer
		if err := p.store.cipher.SealStream(ctx, r.scope, ClassBlob, rec.Ref, bytes.NewReader(next), &buf); err != nil {
			return converted{}, err
		}
		if err := p.store.inner.(domain.ArtifactRewriter).Rewrite(ctx, home, rec.Ref, buf.Bytes()); err != nil {
			return converted{}, err
		}
		if rec.Description != "" && domain.IsSealed(rec.Description) {
			if sv, err := domain.ParseSealed(rec.Description); err == nil && sv.Version != r.plan.Version {
				b, err := p.store.cipher.Open(ctx, r.scope, descriptionClass(rec.Ref), rec.Description)
				if err != nil {
					return converted{}, err
				}
				d, err := p.store.cipher.Seal(ctx, r.scope, descriptionClass(rec.Ref), b)
				if err != nil {
					return converted{}, err
				}
				if err := p.store.inner.SetDescription(ctx, home, rec.Ref, d); err != nil {
					return converted{}, err
				}
			}
		}
		out.changed = true
	}
	r.mu.Lock()
	r.memo[key] = target
	r.mu.Unlock()
	return out, nil
}

// ---- what is inside a blob -------------------------------------------------------------------

var sealedText = regexp.MustCompile(`enc1\.[a-z]\.[A-Za-z0-9%_-]+\.[A-Za-z0-9_-]+`)

// transformable is a blob that may hold sealed texts and tokens: JSON, text
// and gzip of them (an archive file). Any other mime is bytes a recrypt
// leaves as they are.
func transformable(mime string) bool {
	m := strings.ToLower(mime)
	return strings.HasPrefix(m, "text/") || strings.Contains(m, "json") || strings.Contains(m, "gzip") || strings.Contains(m, "x-gz")
}

// transform is the blob's plaintext with every sealed text of the scope
// sealed under the current version and, when the plan re-hashes, every token
// following its blob; changed says whether anything changed (the bytes
// returned are the ones given when nothing did).
func (r *refs) transform(ctx context.Context, home, mime string, data []byte) ([]byte, bool, error) {
	if !transformable(mime) {
		return data, false, nil
	}
	gz := len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b
	body := data
	if gz {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return data, false, nil
		}
		b, err := io.ReadAll(zr)
		if err != nil {
			return data, false, nil
		}
		body = b
	}
	changed := false
	var err error
	body2 := sealedText.ReplaceAllFunc(body, func(m []byte) []byte {
		if err != nil {
			return m
		}
		sv, perr := domain.ParseSealed(string(m))
		if perr != nil || sv.Scope != r.scope || sv.Version == r.plan.Version {
			return m
		}
		for _, class := range domain.KernelContentClasses() {
			plain, oerr := r.p.store.cipher.Open(ctx, r.scope, class, string(m))
			if oerr != nil {
				continue
			}
			sealed, serr := r.p.store.cipher.Seal(ctx, r.scope, class, plain)
			if serr != nil {
				err = serr
				return m
			}
			changed = true
			return []byte(sealed)
		}
		err = domain.New("internal.content_class", "a sealed text inside a blob opens under no class the recrypt knows").WithRetryable(false)
		return m
	})
	if err != nil {
		return nil, false, err
	}
	body = body2
	if r.plan.Replaced() {
		nb, did, terr := renameTokens(body, func(tok string) (string, error) {
			return r.NewToken(ctx, []string{home}, tok)
		})
		if terr != nil {
			return nil, false, terr
		}
		if did {
			body, changed = nb, true
		}
	}
	if !changed {
		return data, false, nil
	}
	if !gz {
		return body, true, nil
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(body); err != nil {
		return nil, false, err
	}
	if err := zw.Close(); err != nil {
		return nil, false, err
	}
	return buf.Bytes(), true, nil
}

func isHex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' }

func boundary(b []byte, i int) bool {
	if i < 0 || i >= len(b) {
		return true
	}
	c := b[i]
	return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_')
}

// renameTokens replaces each name of a blob in b ("art_" and 64 hex digits,
// or 64 hex digits alone) by f's answer, when it gives one.
func renameTokens(b []byte, f func(tok string) (string, error)) ([]byte, bool, error) {
	var out bytes.Buffer
	last, changed := 0, false
	for i := 0; i+64 <= len(b); {
		if !isHex(b[i]) {
			i++
			continue
		}
		j := i
		for j < len(b) && isHex(b[j]) {
			j++
		}
		if j-i == 64 {
			start := i
			if start >= 4 && string(b[start-4:start]) == "art_" {
				start -= 4
			}
			if boundary(b, start-1) && boundary(b, j) {
				tok := string(b[start:j])
				n, err := f(tok)
				if err != nil {
					return nil, false, err
				}
				if n != "" && n != tok {
					out.Write(b[last:start])
					out.WriteString(n)
					last, changed = j, true
				}
			}
		}
		i = j
	}
	if !changed {
		return b, false, nil
	}
	out.Write(b[last:])
	return out.Bytes(), true, nil
}
