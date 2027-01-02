package domain

import (
	"context"
	"strings"
	"unicode"
)

// The search backend seam (docs/2026-12-26-design-embeddings.md §12.1): a
// Retriever indexes documents under a namespace and finds them again by
// meaning, by words or both. A module keeps the source of truth (the text, the
// refs, the access decision) and sends a backend ids, vectors and filters;
// the backend is an index, rebuildable from the source.

// Namespace is the hard boundary of a retrieval backend: one (app, partition,
// kind), derived by the module from what the caller resolved, never from what
// the caller supplies (§12.2).
type Namespace string

// NewNamespace is the namespace of an app's partition and kind. The partition
// may be empty (a kind held app-wide); a part holds no "/", no space and no
// control character.
func NewNamespace(app, partition, kind string) (Namespace, error) {
	for _, p := range []struct{ field, v string }{{"app", app}, {"partition", partition}, {"kind", kind}} {
		if !namespacePart(p.v) {
			return "", Invalid("a namespace part holds no slash, space or control character", Detail{Field: p.field, Message: "no slash, space or control character", Value: p.v})
		}
	}
	if app == "" || kind == "" {
		return "", Invalid("a namespace names an app and a kind", Detail{Field: "app", Message: "an app and a kind are required"})
	}
	return Namespace(app + "/" + partition + "/" + kind), nil
}

// namespacePart reports whether s can be one part of a namespace.
func namespacePart(s string) bool {
	for _, r := range s {
		if r == '/' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Valid reports whether n is a namespace NewNamespace makes.
func (n Namespace) Valid() bool {
	parts := strings.Split(string(n), "/")
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return false
	}
	for _, p := range parts {
		if !namespacePart(p) {
			return false
		}
	}
	return true
}

// Doc is one indexed document: a chunk of a source.
type Doc struct {
	// ID names the document within its namespace (a chunk's ref).
	ID string
	// Text is the (redacted) text of the chunk, for a backend that indexes
	// words or embeds on its own (RetrieverCaps.TextIn).
	Text string
	// Vector is the chunk's embedding, for a backend that searches by vector
	// (RetrieverCaps.VectorIn). Every vector of a namespace has one dimension.
	Vector []float32
	// Hash is what the document was made from (the chunk's content hash and
	// the model's id): an upsert of the same ID with the same non-empty Hash
	// changes nothing.
	Hash string
	// Meta are the fields a Filter selects on (scope, owner, session, source).
	Meta map[string]string
}

// Filter narrows a search, a count or a delete: a document matches when, for
// every key, its Meta holds one of the key's values. An empty filter matches
// every document. A filter is a narrowing of work and never the access
// decision: the module re-checks what comes back (§12.2).
type Filter map[string][]string

// Matches reports whether a document with this Meta passes the filter.
func (f Filter) Matches(meta map[string]string) bool {
	for key, allowed := range f {
		have, ok := meta[key]
		if !ok {
			return false
		}
		found := false
		for _, v := range allowed {
			if v == have {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Selector chooses the documents a delete removes: those whose ID is in IDs
// (when it names any) and whose Meta passes Filter (when it holds any), or
// every one when All is set. A selector that chooses nothing is refused, so
// that an empty value is never a delete of a namespace.
type Selector struct {
	IDs    []string
	Filter Filter
	All    bool
}

// Mode is what a search asks of the index.
type Mode string

// The search modes.
const (
	ModeLexical Mode = "lexical"
	ModeVector  Mode = "vector"
	ModeHybrid  Mode = "hybrid"
)

// The encryption a backend declares (§12.3): who holds the vectors in the
// clear.
const (
	EncryptionNode         = "node"
	EncryptionBackend      = "backend"
	EncryptionBringYourOwn = "bring-your-own"
)

// RetrieverCaps are what a backend does itself.
type RetrieverCaps struct {
	// Lexical, Vector and Hybrid are the modes it answers; a hybrid backend
	// returns a fused list and the module skips fusion.
	Lexical, Vector, Hybrid bool
	// TextIn takes the text of a document (and of a query); VectorIn takes
	// vectors. A backend that embeds on its own has TextIn and not VectorIn.
	TextIn, VectorIn bool
	// Filter reports that the backend honours a Filter exactly. One that
	// does not is over-fetched and filtered by the module.
	Filter bool
	// Encryption is EncryptionNode, EncryptionBackend or EncryptionBringYourOwn.
	Encryption string
}

// Retrieval limits.
const (
	// DefaultRetrieveK is the number of matches a query with K 0 asks for.
	DefaultRetrieveK = 10
	// MaxRetrieveK is the most a query may ask for.
	MaxRetrieveK = 1000
)

// Query is one search.
type Query struct {
	Namespace Namespace
	Text      string
	Vector    []float32
	// K is how many matches to return: 0 is DefaultRetrieveK, and none
	// more than MaxRetrieveK.
	K      int
	Filter Filter
	Mode   Mode
}

// Match is one result: a document's ID, its score and its place (1 is best).
type Match struct {
	ID    string
	Score float64
	Rank  int
}

// Retriever is a search backend (§12.1). Every method refuses a done context
// as unavailable; an unreachable backend is unavailable and retryable;
// input it cannot take is req.invalid. Implementations pass
// domain/retrievertest.Run.
type Retriever interface {
	// Caps says what the backend does itself.
	Caps() RetrieverCaps
	// Upsert indexes docs under ns and returns how many it wrote: a document
	// whose ID holds the same non-empty Hash is left as it is and not counted,
	// so a retry of a write whose reply was lost costs nothing. A batch with
	// one refused document writes none.
	Upsert(ctx context.Context, ns Namespace, docs []Doc) (int, error)
	// Delete removes the documents sel chooses and returns how many there
	// were. Deleting what is not there is no error.
	Delete(ctx context.Context, ns Namespace, sel Selector) (int, error)
	// Count is the documents of ns that pass the filter.
	Count(ctx context.Context, ns Namespace, f Filter) (int, error)
	// Search returns at most K documents of q.Namespace that pass q.Filter,
	// best first, ranked from 1, ties by ID. It names only IDs that were
	// upserted under that namespace and not deleted.
	Search(ctx context.Context, q Query) ([]Match, error)
}
