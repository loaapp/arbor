package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// The body digest (docs/2026-11-11-design-identity.md §2.1, domain.Credential.BodySHA256):
// an authenticator whose proof binds the request's body (a claim holding its
// SHA-256) asks the credential for it, and only then is the body read. The
// edge keeps these rules, in this file alone:
//
//   - Nothing is read unless an authenticator asks (the credential carries a
//     function; building it reads nothing).
//   - The read is bounded before the caller is known, so it is small: the
//     route's own limit where it has one (bodyDigestBounds), else
//     maxDigestBody, the same 1 MiB every JSON route is held to. A constant,
//     not a node flag: it is a ceiling on what an unauthenticated caller can
//     make the node hold, with no deployment that wants it larger than the
//     routes' own limits (configuration policy: a key a deployment sets is a
//     tagged field; this one is the edge's own, as maxJSONBody is). A body past
//     it is refused, domain.CodeBodyTooLarge, never cut short and hashed.
//   - The digest is of the raw bytes as they arrived. No body is the digest
//     of nothing.
//   - A route that streams a large body (bodyDigestStreams) refuses a
//     credential that asks, domain.CodeBodyDigestUnsupported, and reads
//     nothing: the body is never buffered there.
//   - The read happens once per request (bodyDigest below): a second ask,
//     from the same authenticator or the next in the chain, gets the first's
//     answer, and the handler reads the whole body from the copy.

// maxDigestBody bounds the read for a route with no limit of its own
// declared in bodyDigestBounds: maxJSONBody, which every other JSON route is
// held to.
const maxDigestBody = maxJSONBody

// bodyDigestBounds are the routes whose own body limit is not maxJSONBody
// but small enough to hold in memory before the caller is known: a build's
// sources (maxBuildBody, as runBuild reads them). Keyed by the route's
// pattern as the mux has it ("POST /v1/..."); TestTheBodyDigestBoundsNameRealRoutes
// holds the keys to the route table. A module's route with a larger limit
// of its own (the artifacts and quality modules' documents) is held to the
// default here: the read is refused past it, never cut short.
func bodyDigestBounds() map[string]int64 {
	return map[string]int64{"POST /v1/admin/build": maxBuildBody}
}

// bodyDigestStreams are the routes that read their body as a stream or as a
// document past what the edge holds before authenticating: a session import
// (up to maxArchiveBytes, handed to the use case as a reader) and a session's
// artifact upload (up to Deps.MaxArtifactBytes, 15 MiB by default).
func bodyDigestStreams() map[string]bool {
	return map[string]bool{
		"POST /v1/apps/{app}/sessions/import":         true,
		"POST /v1/apps/{app}/sessions/{id}/artifacts": true,
	}
}

// bodyDigest is one request's digest, read once on the first ask.
type bodyDigest struct {
	r       *http.Request
	limit   int64
	streams bool

	once sync.Once
	sum  [32]byte
	err  error
}

// newBodyDigest is the source of r's credential: the route's bound read from
// r.Pattern (set by the mux before the route's middleware runs).
func newBodyDigest(r *http.Request) *bodyDigest {
	b := &bodyDigest{r: r, limit: maxDigestBody, streams: bodyDigestStreams()[r.Pattern]}
	if l, ok := bodyDigestBounds()[r.Pattern]; ok {
		b.limit = l
	}
	return b
}

// read is the credential's source: the same answer, or the same refusal, to
// every ask.
func (b *bodyDigest) read(context.Context) ([32]byte, error) {
	b.once.Do(func() { b.sum, b.err = b.digest() })
	return b.sum, b.err
}

func (b *bodyDigest) digest() ([32]byte, error) {
	r := b.r
	if b.streams {
		return [32]byte{}, domain.New(domain.CodeBodyDigestUnsupported,
			"this route takes its body as a stream and does not hold it to hash it: use a credential that does not bind the request body here")
	}
	if r.Body == nil || r.Body == http.NoBody {
		return sha256.Sum256(nil), nil
	}
	if r.ContentLength > b.limit {
		return [32]byte{}, b.refuse()
	}
	orig := r.Body
	raw, err := io.ReadAll(io.LimitReader(orig, b.limit+1))
	if err != nil {
		err = domain.New(codeBody, "could not read request body").WithCause(err)
		r.Body = refusedBody{err}
		return [32]byte{}, err
	}
	if int64(len(raw)) > b.limit {
		return [32]byte{}, b.refuse()
	}
	r.Body = &heldBody{Reader: bytes.NewReader(raw), closer: orig} // the handler reads it again, whole
	return sha256.Sum256(raw), nil
}

// refuse is the refusal of a body past the bound. What was read of it is not
// given back: the handler's reads fail with the same refusal, so an
// authenticator that ignores the error cannot let a cut-short body through.
func (b *bodyDigest) refuse() error {
	err := domain.New(domain.CodeBodyTooLarge, fmt.Sprintf("the request body is past %d bytes, the most that can be held to check a credential that binds it", b.limit)).
		WithDetails(domain.FieldDetail("body", "too_large", fmt.Sprintf("limit %d bytes", b.limit)))
	b.r.Body = refusedBody{err}
	return err
}

// heldBody is the body as read, handed to the handler.
type heldBody struct {
	io.Reader
	closer io.Closer
}

func (b *heldBody) Close() error { return b.closer.Close() }

// refusedBody fails every read with the refusal that was made.
type refusedBody struct{ err error }

func (b refusedBody) Read([]byte) (int, error) { return 0, b.err }
func (b refusedBody) Close() error             { return nil }
