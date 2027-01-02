# Search with embeddings

**Design · accepted, 2026-12-26 · written with Claude; the owner's rulings D7 to D11 are folded in (§2.1). Wave E1 is built (2027-01-02, §17); nothing else is.**

Written 2026-12-26 as the brief for search's second stage: embeddings computed through the
model gateway, a hybrid ranking of the lexical and the vector result, and today's BM25 kept
as the answer whenever no embedding model is configured or reachable. It answers the
roadmap's row "Search stage two" (`docs/roadmap.md`, P3 feature) and the open line of
`docs/model.md` ("Search beyond lexical"). It meets the content-encryption row of the same
roadmap (P1 feature) head on, because a vector is derived from content and a search over
vectors has to compute on it (§6). Where this document and the code disagree, the code wins.

## 0. The shape in one paragraph

A kind of artifacts that declares `search: 'hybrid'` (the value exists today and runs
lexical, with the lint warning `artifacts/hybrid-is-lexical`) and an app's memory notes that
opt in are cut into **chunks**; a node service embeds the chunks in the background through
the gateway and keeps the vectors in the module's own store, beside the rows they were made
from; a query is ranked twice, by BM25 as today and by cosine over the vectors of the
caller's visible scope, and the two lists are fused by reciprocal rank. With no embedding
model, or with the gateway refusing, or for a chunk not yet embedded, the answer is BM25
alone, as it is now. Vectors are plain `float32` blobs searched exactly in Go, not a pgvector
index: it is the one choice that works on all three stores, in the tests, and under encryption
(§5, §6). Each module owns its vectors; they share a small library of ranking code, not a
service.

Since the owner's rulings of 2026-12-26 (§2.1), what is embedded and indexed is **redacted
text**: a PII detector, whose seam the content-encryption brief defines
(`docs/2026-12-26-design-content-encryption.md` §14A), replaces identifiers with typed
markers before a chunk is embedded or indexed. The index is stored clear when a detector
ran, and sealed and searched in the node's memory when none did; the node's status says
which (§6).

## 1. What exists today

### 1.1 The lexical index (`textindex`)

- `textindex/index.go` is a package that imports nothing of ours (`index.go:1-6`). It splits
  text files into sections at Markdown headings (`Section`, `index.go:33`), tokenizes lower
  case with a light stemmer (`Tokens`, `index.go:373`) and scores sections with BM25,
  k1 1.2 and b 0.75 (`index.go:106-111`). `New(files map[string]string)` (`index.go:59`)
  builds it, `Search(query, allow, limit)` (`index.go:114`) returns `Hit{Path, Heading,
  Snippet, Score}`, at most `MaxLimit` 20 (default 5), and `Read` returns one section whole.
- It is **immutable, in memory and never persisted**: the document frequencies and every
  section's term counts live in Go maps. A caller rebuilds it from the text. There is no
  update in place, so a changed document means a rebuild of the whole index.
- Its four users: the artifacts module (below), the bundle's reference files
  (`module/artifacts/module.go:421-456`, one index per build hash, cached up to `cacheMax`
  1024), `arbor docs search` over the shipped documents (`cli/docs.go:108`, built per call) and
  the lint rules of skills (`script/build/lint_skills.go`).

### 1.2 Every search Arbor has

| Search | Inputs | Scoring | Limits |
|---|---|---|---|
| **Artifacts**, `Module.Search` (`module/artifacts/search.go:183`), the agent tool `search` (`tools.go:35,437`), the module method `search` (`capability.go:164,266`), the HTTP route over the module | a query of at most `MaxQuery` 512 bytes (`search.go:33`), the kinds, a limit | BM25 per (app, scope, kind) index, hits merged and sorted by score, source, ref, section (`SortHits`, `search.go:38`) | an index is rebuilt when the set of live version paths changes (`search.go:106-132`; a path carries the version, `types.go:125`, so every write invalidates the scope's whole index); at most `searchIndexMax` 256 indexes, then the map is cleared (`search.go:87,134`); the whole content of a scope is read into memory to build one |
| **Bundle reference files**, the agent's `.docs({search: true})` | same | BM25 over `docs/` files, allowed by the agent's `paths` (`capability.go:48`, `textindex.Library`) | built once per build hash; the lint rule warns when the app ships none (`lint_skills.go:54,203`) |
| **Memory notes** (`module/memory`) | **none**: there is no search. An agent has `remember`, `recall(key)` and `forget` (`module.go:41,303`); the window shows a working-memory index of keys and one-line descriptions (`module.go:438-512`). | none | an agent finds a note only by a key it can see; many notes means a long index in the window |
| **Tool search** (`tool_search`, progressive loading) | a query over the agent's resolved tools | `domain.LexicalToolSearch`: name exact, prefix, substring, plus description token overlap (`domain/tools.go:215-223`); `tools/search.go:3-13` | a seam, `ToolSearcher`, "another (embeddings over the descriptions...) is passed to the root's `WithToolSearcher`" (`options.go:314`): a second customer of the embedder of this design |
| **Quality's match prefilter** (`module/quality/find.go:17-25`) | an eval's matcher, bounds (sessions created in a window, a count) | not a text search: a listing prefilter, then each session matched in Go by the matcher | bounded by rows and a cursor; no ranking |
| **Console views and the CLI's lists** | filters | none | none are searches by meaning |

The kinds already carry the opt-in this design needs: `Kind.Search` is `none | lexical |
hybrid` (`module/artifacts/declare.go:83,123-124,253`), the SDK types it (`sdk/src/modules/
artifacts.ts:29-38,168`, "`'hybrid'` runs lexical until embeddings land"), and the lint rule
`artifacts/hybrid-is-lexical` (`script/build/lint_artifacts.go:58`) warns about it. A bundle
that wrote `hybrid` today has said what it wants.

### 1.3 The model gateway

- A **provider** is `model.Provider{Name, Capabilities, Generate}` (`model/model.go:24-29`),
  one per API: `chat` (Chat Completions, "what open-weight model servers implement (Ollama,
  http://localhost:11434/v1...)", `model/chat/chat.go:2,78`), `responses` and `anthropic`
  (`model/providers/providers.go:60-62`). There is **no Bedrock provider**; Bedrock, a LiteLLM
  gateway or Cloudflare's AI Gateway are reached as a `chat` endpoint by their OpenAI-
  compatible face. A provider takes an `Endpoint{BaseURL, APIKey, Headers, HTTPClient}`
  (`model.go:50`); a `domain.ModelConfig` (`domain/modelconfig.go:67-146`) names the provider
  record, model, API, base URL, secrets, limits (`Limits`: max concurrent and per minute) and
  a stated `Price`. Credentials resolve in the call's context through the node's secret chain
  (`providers.ForIn`, so an app's own key beats the environment's).
- **There is no embeddings call anywhere.** `Provider` has only `Generate`; a grep for
  "embedding" finds roadmap rows, two "left out" lines (`docs/model.md:4312`,
  `docs/2026-11-09-design-coding-tools.md:619`), the `ToolSearcher` comments and the SDK's
  `hybrid` note. Anthropic's API has no embeddings endpoint (its documentation points to a
  partner); `chat` endpoints do: `POST {base_url}/embeddings` is OpenAI's shape, served by
  OpenAI, Ollama (`/v1/embeddings`), LiteLLM, Cloudflare Workers AI through its gateway and
  Bedrock's Titan and Cohere models once fronted by a gateway that speaks it.
- The gateway (`model/gateway/gateway.go`) runs a candidate list with fallbacks (`call.run`,
  `candidate`, `attempt`, `gateway.go:360-745`), an **admission** control per endpoint (a
  concurrency cap and a per-minute token bucket, `admission.go:10-60`), **budget and rate
  holds** (`gateway.go:200-275`) and the **breaker** per endpoint and model (`model/breaker`:
  closed, open, half open, throttled; Local, and a fleet one over the ephemeral store). Cost
  is priced after a call: `account` (`gateway.go:745`) fills `Response.Cost` from the
  provider's figure, a price the config states, or the sheets (`model/price`: the built-in
  `builtin.yaml`, per million tokens; a model it does not list is **unpriced, recorded as
  unknown, never zero**). Spans carry the cost attributes.
- **The meter** (`domain/meter.go`) is per actor and per subtree of a session, kernel-owned,
  committed with a step: a cost with no session has no meter to land on. A tool reports its
  cost through its call handle (`ToolCall.ReportCost`, `domain/toolcall.go:25`, `toolcall_
  test.go:38-43`), which the step records. Quality's grader solves the sessionless case by
  running as a service identity in a session of its own; embedding a background chunk has no
  such session.

### 1.4 The stores

- **Postgres.** Production targets a managed Postgres 17 (an RDS or Aurora class instance
  offers pgvector as an extension; to confirm for the target). The **tests' Postgres is
  `embedded-postgres` v1.34.0, server 17.5** (`store/integtest/integtest.go:127-131`, the
  zonky binaries, cached in `~/.embedded-postgres-go`). Its `share/postgresql/extension`
  holds the contrib set (`pg_trgm`, `pgcrypto`, `btree_gin`, `hstore`, `citext`, `ltree`,
  `unaccent`, `pg_stat_statements`, ...) and **no `vector.control`**: checked on the cached
  17.5 darwin-arm64 build. CI's AWS runners use the same cache (`ci.yml` around 927-971,
  initdb and the binaries copied to the runner). pgvector cannot be created in the tests
  without shipping a compiled `vector.so` per platform into that cache. The schema checker
  refuses a database whose tables differ from a fresh bootstrap (`schema_check.go`), and a
  `CREATE EXTENSION` is a statement it already knows to classify (`schema_check.go:712`,
  `schema_check_test.go:273`, pgcrypto), so an extension is possible in principle, not free.
- **SQLite.** The single-node store is `modernc.org/sqlite` v1.60.1, the pure-Go driver
  (`store/sqlite/sqlite.go:27`), one connection (`SetMaxOpenConns(1)`, `store/sqlite/
  backup.go:114` area). It cannot `load_extension`; **sqlite-vec is C** and cannot be
  loaded into it. A different driver (cgo, or a WASM build) would change the build and the
  cross-compiled `arbor` binary, which is a decision of its own and not warranted by search.
- **Memory.** Every abstraction needs an in-memory implementation that models failure
  (`CLAUDE.md`, "Every domain abstraction"), with a contract suite shared with the real ones
  (`module/memory/storetest`, `module/artifacts/storetest`). A module's store is its own
  interface with `store/memory|sqlite|postgres` and tables of its own on the node's handle
  (`module/artifacts/store/{memory,sqlite,postgres}`, `schema.sql` in each).
- **The module shape** this design reuses: a module imports `domain` and `module` only and
  never another module; a hook the root hands it reaches outward (quality's `Host`, `Archiver`;
  the outbound module's `Formatter`); a **node service** is `Module.Run(ctx)` under a lease
  (`module/schedules/fire.go:192`, quality's runs); a section of settings is a tagged struct
  (`Module.Settings()`, nil today for artifacts and memory); an app's `uses` declares what an
  app needs.

## 2. Decisions

| # | Decision | Recommendation |
|---|---|---|
| D1 | Where embeddings are called | A new optional face on a provider, `model.Embedder`, and `Gateway.Embed`, reusing resolution, admission, breaker and pricing; chat API first (`/embeddings`) |
| D2 | Where vectors live | Each module keeps its own rows (artifacts, memory, the build's docs), `float32` blobs, exact search in Go; a shared pure library for chunking, cosine and fusion |
| D3 | Index technology | No pgvector, no sqlite-vec, no external vector database in the first build; pgvector or an external backend later, as an accelerator or a plugged retriever behind the same interface, usable on a redacted (clear) index (ruling D7, §6, §12.3) |
| D4 | Encryption and redaction | The index holds redacted text (typed markers from the PII detector, content-encryption brief §14A); it is stored clear only when a detector ran, else sealed under the (app, partition) key and searched in the node; the node status reports the mode; no blanket `store_clear` (ruling D7, §6) |
| D5 | Opt-in and fallback | `search: 'hybrid'` on a kind (exists), a `uses.memory` search flag, `embedding` settings; no model means BM25 alone, silently correct, never an error |
| D6 | Who pays | The app: daily caps per app only; usage recorded per (app, partition, day) so a per-partition cap can come later; a cap pauses indexing and search keeps working; a query's own embedding is reported as the tool call's cost (ruling D9) |
| D7 | Session history | Not embedded in the first stage |
| D8 | Pluggability | Three seams, each a Go interface with a contract suite, an in-memory implementation and a built-in default, replaced by a `With…` option on the root: the embedder, the retrieval backend (index and search) and the fuser (§12) |

### 2.1 The owner's rulings, 2026-12-26

The brief's own decisions above are numbered D1 to D8 in this document. The owner's rulings
of 2026-12-26 are cited here as "ruling D7" to "ruling D11" (the numbers of the
coordinator's list, which also holds D1 to D6 and D12 to D14 for the other two briefs).

- **Ruling D7, redacted index.** Index redacted text, with typed markers from the PII
  detector, before embedding and BM25. The index is stored clear only when a detector ran;
  otherwise it is sealed and searched in memory. The node status reports the mode. A
  detector catches identifiers, not sensitive facts, and the brief says so. Agents are
  instructed to search semantically; an exact-value search means opting out of encryption,
  or an external system reached through tools. There is no blanket `store_clear` (§6).
- **Ruling D8, memory search.** `search_notes` ships in stage two, after artifacts (wave E6).
- **Ruling D9, caps.** App caps only; usage recorded per (app, partition, day).
- **Ruling D10, hosted models.** Any model is allowed, stated plainly in the settings' words
  and the node status. "Require redaction before sending" is an opt-in setting per embedding
  endpoint or provider, since some (Bedrock, for one) are trusted with personal data (§6, §9).
- **Ruling D11, dev model.** `nomic-embed-text` through Ollama (§10).
- **Ruling D1, key scope** (content-encryption brief): the key is the (app, partition) key,
  never a placement key; this brief says so wherever it named a placement.

## 3. What is embedded, and how it is cut

### 3.1 The sources

1. **Artifacts of a kind that declares `search: 'hybrid'`.** The declaration already says it;
   the lint warning `hybrid-is-lexical` goes away when stage two lands. Instances written
   before the model is set are backfilled (§4.3).
2. **Memory notes**, where the app opts in (`uses.memory: { search: true }`, written beside
   its other options). Memory has no search today, so stage two also gives it a first one,
   an agent tool `search_notes(query)` over the notes the agent may see, lexical alone with
   no embedding model and hybrid with one (ruling D8: it ships in stage two, after
   artifacts, as wave E6). This is also the answer to a long working-memory
   index: a model asks for what it needs by meaning.
3. **The bundle's reference files** (`docs/`), which the agent searches with `.docs({search:
   true})`. They are the same for every session of a build: embed once per build hash, keyed
   by it, paid by the app at the first query after publish or at publish by a flag.
4. **Not in this stage:** session history (ledger text, messages, tool results). It is the
   largest, the most sensitive and the most transient content, it changes with every step, a
   fork copies it, and a person-facing search of it belongs to the Activity view and the
   quality module's matchers. A later row, once the first three have a cost figure.
5. **Not an embedding of tool descriptions** at first, though the `ToolSearcher` seam is
   there (`domain/tools.go:219`): the tool set of an agent is dozens, not thousands, and the
   lexical default is deterministic. The seam is the second customer of `Gateway.Embed`.

### 3.2 Chunking

A chunk is what is embedded and what a hit returns. The rules, by kind of content:

- **Markdown and text** (artifact documents, reference files): the sections `textindex`
  already makes at headings. A section longer than **512 tokens** (counted as four
  characters a token, since the real tokenizer is the provider's) is split at paragraph
  breaks into pieces of about 400 tokens with a 50-token overlap; a section shorter than 64
  tokens is joined to the next of the same parent. Each chunk's embedded text is **the heading path
  then the body** ("Combat > Initiative\n..."), the cheap form of what Anthropic's
  *contextual retrieval* does with a model-written context line: the chunk says where it
  came from. An LLM-written context per chunk is **left out**: it costs a model call a chunk
  and the headings give most of the lift for these documents. The flag is a later row.
- **Structured kinds** (a kind with a JSON schema): one chunk per instance, the fields
  rendered as `key: value` lines in the schema's order, long string fields cut as above and
  the rest of the instance repeated as the chunk's prefix, capped at 8 KiB.
- **Memory notes:** one chunk per note, `description` then `text`; a note longer than 512
  tokens is cut as above. A note is short by design (`remember` says "a short note").
- Every chunk has a **content hash** (SHA-256 of its embedded text and of the model id) so a
  re-embed is skipped when neither changed, and a **ref** to its source (artifact id and
  version, note key, build hash and file) plus the heading path.

### 3.3 Why not larger or smaller

A chunk at the heading is what the lexical side already returns, and what `read(ref,
{section})` already reads whole, so a hybrid hit has the same shape as a lexical one
(`Hit{Source, Ref, Section, Snippet, Score}`): no tool contract changes. Fixed windows with
no regard to headings (LangChain's recursive splitter default) or semantic splitting by an
embedding model (LlamaIndex's `SemanticSplitterNodeParser`) both cost more and lose the
anchor the heading path gives; sentence windows with parent expansion (LlamaIndex) is what
`read` already is: the hit is the small unit, `read` returns the section.

## 4. When it happens, and what it costs

### 4.1 At write, then async

A write to an artifact or a note commits its row as today and, **in the same module-store
transaction**, replaces the source's chunk rows (text hash, no vector yet, state `pending`).
Nothing waits for the model: a write is never slower, never fails and never costs because of
embedding. A node service `Module.Run` (the pattern of `schedules`) takes pending chunks in
batches, **leased per (app) in the module's own store** so one node embeds a batch and a
crashed node's lease lapses; it calls the embedder through the root's hook, writes the
vector with its model id, dimension and hash, and marks the chunk `ready`. A failure retries
with backoff and a bounded count, then marks `failed` with the reason (an operator view and
`arbor ... search status` show the counts); the chunk stays searchable lexically throughout.

A search over a source with pending chunks ranks the ready chunks by both lists and the
pending ones by BM25 only: the fusion handles a chunk absent from the vector list with no
special case (§7.1).

### 4.2 The model changes

The setting names the model; every vector row carries `(model_id, dim)`. A query embeds with
the **current** model and compares only to rows of that model id: a row of another model is
never compared, because cosine across embedding spaces is noise. When the setting changes,
rows of the old model are marked stale and the same service re-embeds them (the old vector is
deleted when the new one is written; a search meanwhile degrades to BM25 for the
unconverted, never to a mixed ranking). A different **dimension** is only a different model
id: nothing is truncated or padded. Matryoshka-style truncation of a model that supports it
is a setting (`embedding.dimensions`) passed to the provider, part of the model id.

### 4.3 Backfill

A source declared `hybrid` with existing instances, or a model newly set, is the same state
as a stale row: the service finds sources with no chunk rows (a keyset walk by (app, scope,
id), a cursor kept in the module's store like the consistency checker's) and cuts them.
Backfill is paced by the same per-app budget and the endpoint's admission limits (§4.4), so
a 50,000-note app does not drain a daily cap in a minute: it takes days at a modest cap, and
`search status` says how many chunks are left.

### 4.4 Cost and who pays

- The call is made through the gateway, so the endpoint's admission limits, the breaker and
  the price (`model/price`, a configured sheet with the model listed; a local model priced
  at zero is a statement, `builtin.yaml` header) apply as they do to a chat call. An
  embeddings response carries input tokens only; the gateway prices them with the same
  `per_million.input`, so no new price field.
- **The app pays.** The environment's operator pays the provider; an app's embedding spend
  is a row in the module's store, `search_usage(app, partition, day, tokens, micros, calls,
  unpriced_calls)`, written with the batch. `embedding.max_micros_per_day` (app scope, an
  `arbor:"app"` setting) is a cap the service honours by pausing, with `search status`
  reporting "paused at the day's cap". An unpriced model counts tokens and has no money cap
  (the same "unknown, never zero" rule); a token cap `embedding.max_tokens_per_day` covers it.
  The partition is recorded so a deployment that bills by tenant can, and a per-partition cap can be added later; the cap is the app's alone (ruling D9). A cap hit **pauses indexing**: search keeps working on what is already indexed, and answers lexically for the rest.
- **A query's embedding** is one short input made inside a tool call: the tool **reports it
  as the call's cost** (`ToolCall.ReportCost`), so the session's meter and its caps see
  what a search costs, as they see a model call. A route called by a person (not an agent)
  writes the usage row of the app's day. A failed or refused embedding of the query falls
  back to BM25 for that query and says so in the reply's `mode` field (§7.4).
- A rough figure, for the owner's sense of scale: at four characters a token and a typical
  small embedding model's published prices on the order of a few cents per million input
  tokens, a hundred thousand 400-token chunks is 40 million tokens, a dollar or two. The
  figure is a build task to confirm against `price/builtin.yaml`, which has no embedding
  model today.

## 5. Where vectors live

### 5.1 The options

| Option | For | Against |
|---|---|---|
| **pgvector** (HNSW or IVFFlat) in Postgres | one query does filter and nearest-neighbour; HNSW has the better recall and speed at a million rows; IVFFlat builds faster and smaller but needs training data in the table before the index is made | absent from `embedded-postgres` (§1.4), so the contract suite cannot run it without shipping a build; no equivalent on SQLite; a vector column is clear, which is acceptable only for a redacted index (§6); a filtered HNSW query on a selective filter can return fewer than k rows (pgvector's `hnsw.ef_search` and, since 0.8, iterative scan) |
| **sqlite-vec** | what pgvector is for SQLite | C, so not loadable by `modernc.org/sqlite`; a different driver is a build change |
| **A pure-Go index in memory** (a Go HNSW library, or a flat scan) | works everywhere, testable, one implementation for all stores | an index per scope in each node's memory, rebuilt on a node's start; for a scope of 100,000 chunks of 768 floats a flat scan is about 300 MB and tens of milliseconds, an HNSW costs more memory on top |
| **An external vector database** (Qdrant, Pinecone, Redis vector search) | scale and features | a fourth technology (`CLAUDE.md`: "Three technologies, no more"); a second place content lives, erases and checks must reach; MemoryDB's vector search would make Redis a store of content, which it is not |
| **Exact search in a store table** (`float32` blobs) | the same schema and contract suite on memory, SQLite and Postgres; erase, fork, archive and the consistency checker are the module's own; a sealed index by the codec as for any content column, a redacted one clear (§6) | a scan per query: linear in the scope's chunk count |

### 5.2 Recommendation: blobs, exact search, per-scope cache

Each module (artifacts, memory) gets a table `<module>_chunk` beside its source table on the
node's handle: `(app, scope, source ref, chunk no, heading, text hash, state, model_id, dim,
vector BLOB, attempts, error)`, `bytea` on Postgres, with the module's store interface
(`PutChunks`, `PendingChunks(lease)`, `SetVector`, `Chunks(scope filter)`, `DeleteSource`,
`DeleteSession`, `CopySession` for a fork, `SessionRows` for the checker), the three
implementations and a contract suite `storetest`, as every module store has. The bundle's
docs get a small table keyed by build hash in the artifacts module.

A query resolves the caller's visible **scopes** exactly as the lexical search does
(`readKeys`, `treeKeys`, `visible` in `module/artifacts/search.go:196-216`), loads those
scopes' ready vectors, computes cosine in Go and keeps the top k. To keep it off the
critical path:

- vectors are held **decoded in an LRU of per-(app, scope, kind) matrices** in the module,
  bounded in bytes (an `embedding.cache_mib` node flag, the sibling of `searchIndexMax`'s
  count), invalidated by the same version signature the lexical index uses;
- a scope's matrix is a flat `[]float32` with norms precomputed, so a scan is a tight loop;
  `dim` 768 and 100,000 chunks is a scan in the tens of milliseconds on one core, which is
  within a tool call's budget and is measured in E3 before the claim stands;
- **the threshold at which exact search stops being enough** is a measured number, not a
  guess: the build records query latency at 10^3, 10^4, 10^5 and 10^6 chunks per scope on
  each store. Past it, an **accelerator** is added behind the same interface: pgvector HNSW
  on Postgres where `pg_available_extensions` lists it (a column of type `vector` beside
  the blob, built in a migration step the first production path will have anyway), an
  in-memory HNSW elsewhere. The exact scan remains the reference and the fallback, and the
  accelerator is held to the exact result's recall in the contract suite.

Why a partition's scope is small: a tenant's notes and documents are the unit of scale
(`docs/2026-11-07-design-placement.md`: the partition is the tenant); a scan is over one
(app, partition)'s rows. The large-scope case, an app-wide kind of a million chunks, is exactly
where the accelerator earns its keep and where the owner's eventual numbers decide.

### 5.3 Versioning

`model_id` is `<api>:<model>[:<dimensions>]` as the setting resolves it, stored on every
row. A row's schema carries no `vector(768)` type, so a model of a different size needs no
migration: the blob's length is its dimension, checked against `dim` on read. The schema
check (`schema_check.go`) sees plain tables.

## 6. Redaction and encryption: are vectors content?

Rewritten after the owner's ruling D7 (2026-12-26). The content-encryption brief
(`docs/2026-12-26-design-content-encryption.md`, accepted the same day) seals content under
**one key per (app, partition)** (its D1, never a placement key), wrapped by the app's, the
environment's and the root. This design has to answer for three things: the **chunk text**,
the **vector** and the **BM25 vocabulary**. The PII detector it relies on is that brief's
(§14A: `domain.PIIDetector`, `arbor.WithPIIDetector`, the finding with its `Redacted` text
and `Spans`, the built-in default `NoPII` that flags nothing, the suite `piitest`, wave
C11); this brief uses it and does not redefine it.

**The index holds redacted text.** A chunk is cut from the source, then the detector
replaces each value it finds with a typed marker (`[EMAIL]`, `[PHONE]`, ...), and the
embedding, the BM25 terms and any stored text are made from the redacted text only. A
query is redacted the same way before it is embedded. The chunk row keeps offsets into the
**source** (the finding's spans map between the two), so a hit's snippet is still cut from
the source at read time through the source module's own access check and decrypt: the
snippet is the real text, the index is not. Two modes follow from whether a detector ran
("ran" means a detector other than the built-in default is configured; the default flags
nothing, so a node with no detector is in the second mode):

| Mode | The index | Where it is searched |
|---|---|---|
| **Redacted, clear** (a detector ran) | vectors, chunk rows and any persisted terms are stored clear: they hold markers where identifiers were | in the node, or in SQL: pgvector, and a plugged external backend, become usable on it (§5.2, §12.3) |
| **Sealed** (no detector ran) | the vector blob is sealed as content under the scope's key, through the codec at the module store seam | in the node's memory only, from decrypted vectors per (app, partition, kind), as the artifacts search is; the database never sees a float |

The node's status (`search status`, and the node's own status route) **reports the mode**
and, in the first, the detector. Each chunk row records the mode and the detector's id and
version it was made under, and a row of another mode is re-embedded, never mixed, as a row of
another model is (§4.2): adding, changing or removing a detector marks the index stale and
the backfill (§4.3) rebuilds it.

**The limit, stated plainly.** A detector catches identifiers (names, emails, account
numbers), not sensitive facts. "The patient has a rare blood disorder" passes a detector
unchanged, and so does its embedding. Redaction is therefore a deliberate trade the setting's
words and the node's status say aloud, not a guarantee of privacy: an app whose sensitive part
is the facts runs with no detector (the sealed mode) or keeps the content in a system it
reaches through tools. Embeddings of unredacted text are known to leak much of their source
(Vec2Text and its successors recover short texts, names and numbers from a dense vector of a
common model), which is why an unredacted index is never stored clear: there is no blanket
`embedding.store_clear` (the first draft's option B is dropped).

**What this asks of agents and authors.** Search is by meaning. The tool's description
(§7.3) tells the agent to describe what it wants rather than quote an exact value, and the
docs say that an exact-value search (find the note with this email) is not what the index
does: it needs the app to opt out of encryption for that content, or an external system the
agent reaches through its tools.

**The hosted model sees the text it is sent.** What goes to the embedding endpoint is the
redacted chunk when a detector ran and the whole chunk when none did. Any model is allowed
(ruling D10), and the setting's words and the node's status say plainly which model, whether
it is hosted, and whether the text is redacted before it leaves. Some providers (Bedrock, for
one) are trusted with personal data and the owner does not want redaction forced on them; for
the ones that are not, **`embedding.require_redaction`** is an opt-in per embedding endpoint or
provider (§9): when it is on for the endpoint in use, a chunk no detector has run over is not
sent, indexing pauses with `search status` saying "paused: redaction required, no detector",
and search answers lexically (§7.4). Off is the default.

**The BM25 vocabulary.** `textindex` is built in memory from the source's text and **never
persisted** (§1.1), so no vocabulary or posting list exists at rest: it is not a stored leak.
For a kind or a note set that searches by hybrid, the in-memory index is built from the
redacted text too, so both lists are drawn from what the index holds. The artifacts module's
existing lexical-only search is unchanged (content-encryption brief §11). If a later stage
persists posting lists for speed, they follow the mode rule above: clear when redacted, sealed
otherwise.

**What the content-encryption design's field list gets.** `artifacts_chunk.vector`,
`memory_chunk.vector` and the docs table's vectors are classed by mode: sealed through the
codec when no detector ran, clear when one did (the policy table says `seal|clear by index
mode`, and the honesty test in `internal/boundaries` checks both branches). The chunk's ref and
offsets are control (clear). The heading path is dropped from the row and read from the source
at hit time (a heading is text and may hold an identifier), so a chunk row holds no text, only
the vector. The usage row (`search_usage`) is cost, control and clear. Telemetry never carries
a chunk's text or a query (the scrubber seam), only counts and the cost attributes.

**Recommendation (D4):** index redacted text; store it clear only when a detector ran and
sealed otherwise; report the mode; persist nothing of the lexical index; sequence the build so
the chunk table is written **through the module store seam the codec will wrap** (all reads and
writes in one interface), so the codec lands on it without a change. If content encryption is
not built before stage two, the vector column ships in clear *only on stores where the content
columns are also clear*, and the codec adds it to the list; there is no state in which text is
sealed and an unredacted vector is stored clear.

## 7. Query

### 7.1 Hybrid ranking

Two ranked lists over the same candidate chunks the caller may see, **BM25** (as today, per
chunk instead of per section only where a section was split) and **cosine**, are fused by
**reciprocal rank fusion**: `score(c) = sum over lists of 1/(60 + rank_list(c))`, with the
constant 60 of Cormack, Clarke and Büttcher's original and of the search engines that
adopted it (Elasticsearch's `rrf`, OpenSearch's search pipelines, Azure AI Search, Weaviate's
hybrid). RRF needs no score normalisation (BM25's scale and cosine's do not compare), has
one constant and degrades gracefully: a chunk in one list only still scores, which is what a
pending chunk, a query the embedder refused, or a query of rare tokens needs. The alternative
the field uses, a weighted sum of normalised scores (LlamaIndex's `alpha` in hybrid mode, and
LangChain's `EnsembleRetriever`, which is in fact weighted RRF), needs a tuned weight per
corpus and is **left out**; a `weights` pair `[lexical, vector]` in the fusion is the one
knob kept, default `[1, 1]`.

Each list takes the top `max(4k, 50)` before fusion. The fused score is rounded as today's
(`1e4`) and ties break by source, ref, section, as `SortHits` does, so a hybrid result is as
deterministic as the lexical one for a given vector set (and for a scripted embedder, §8).

**A re-ranker** (a cross-encoder or an LLM scoring each of the top 20) is the usual next
step in retrieval pipelines (Cohere Rerank, LlamaIndex's `LLMRerank`, Anthropic's contextual
retrieval write-up reports reranking on top of contextual embeddings and BM25 giving the
largest drop in failed retrievals). It costs a model call a query and a latency. **Left out
of stage two**, and the seam is kept: `Rerank(query, hits) hits` as an optional step after
fusion, on the model gateway's `Generate`, for a later wave once there is something to
measure it against.

### 7.2 Scope and access: identical to the source's

The vector list is computed **only over chunks whose source the caller may read**, by the
same functions that decide the lexical list's: `SearchKinds`, `readKeys`, `treeKeys` and
`visible` for artifacts (`search.go:162-216`), the note filter and the actor's scopes for
memory (`Filter.Admits`, `memory/store.go`). Filtering is applied to **candidate chunks
before the cosine**, not to the top k after (post-filtering a global top-k would leak the
existence of hidden documents by their absence and under-fill the page). A participant's
private cells, an agent's private cells and a partition's separation hold because the matrix
is loaded per (app, scope, kind) of the caller's resolved keys and no other. The access rule
is not restated in the new code; it is the same call, and a contract-level test asserts that
for the same caller the hybrid and the lexical results are drawn from the same set of source
refs.

### 7.3 The surface

- **Agent tool** `search` (artifacts) and a new `search_notes` (memory): the existing
  arguments (`query`, `kinds`, `limit`) plus an optional `mode`: `hybrid` (the default
  when ready), `lexical`, `semantic`. The result keeps its fields and adds `mode` (what ran:
  `hybrid`, `lexical`, and `lexical_fallback` with a short `why`: no embedding model,
  embedder unavailable, the breaker open, the day's cap). A hit's `score` is the fused
  score; `source`, `ref`, `section`, `snippet` are as now, so `read(ref, {section})` follows.
  The tool's description says what is searchable and whether meaning is in play, as the
  lexical one lists its sources (`tools.go:430`), and **instructs the agent to search by
  meaning**: describe what is wanted in words, not an exact identifier, since the index holds
  redacted text (§6). An exact value is looked up through an external system the agent
  reaches through its tools, or the app opts that content out of encryption.
- **HTTP route:** the module's `GET /search` (`?q=, ?kinds=, ?limit=`, `routes.go:28,53`) gains `?mode=` in place (no new path, no alias) and the memory module's
  equivalent, both under the access rules of their module. `@arbor/client`'s search gains
  `mode` and the reply's `mode`.
- **CLI:** `arbor ... search status` (the counts by state, the model, the cap and the day's
  spend) and `search reindex` (marks a scope stale; `--yes`, since it spends). The command
  names are the module's, in the noun grammar of `CLAUDE.md`; fixed in E5.

### 7.4 The fallback

The ladder, every step silent to the caller but for `mode`: **(1)** no `embedding.model` set
for the app: BM25, as today, no embedder is built, no row is written. **(2)** The model is set
and the call to embed the query fails (breaker open, endpoint down, over the cap, a timeout of
a bounded few seconds): BM25 for this query, `mode: lexical_fallback`. **(3)** A scope with
no ready vectors yet: BM25 over it, the rest hybrid. **(4)** A chunk pending or failed:
present in the lexical list only. A node never fails a search for want of an embedder;
tests assert the ladder with each fault of the gateway (§8).

## 8. Determinism and tests

- **A scripted embedder**, in `model/scripted` beside the scripted chat model, implementing
  `model.Embedder`: a function from text to a vector, default **a hashed bag-of-words
  projection to a small dimension (say 32)** so that texts sharing words are near, texts
  sharing none are far and the result is exactly reproducible across machines; a map for
  chosen vectors; faults (an error, a refusal, a timeout by an injected clock, a wrong
  dimension). The tests of every module run on it; no live provider is needed for any
  contract.
- **The embedder contract**, `modeltest`'s sibling: batch in, vectors out in order, the
  dimension stable, an input too long refused as `req.invalid` with the limit, usage tokens
  reported, an empty input refused. Run against the scripted one and, where a local server
  is present, against Ollama (a test that asks `tooltest`, as with Docker, and fails where CI
  names it required).
- **The chunk store contract** (`storetest` per module): put and replace chunks on a source
  write; pending lease with expiry and one winner; `SetVector` at the right state only; a
  vector of a stale model not returned; delete by source, by session, by scope; a fork's copy
  as of a position; the consistency checker's rows; erase and purge leave no chunk.
  The in-memory store models the faults the others do (`Unavailable`, `FailNext`, a lease
  expiry, a write applied with its reply lost) with a scenario for each, per
  `CLAUDE.md`.
- **Search behaviour:** RRF is a pure function with property tests (a list's order is
  preserved among its own; a chunk in both lists outranks its position in either alone;
  determinism; the weights); the access test of §7.2; the fallback ladder; the cap pauses
  the service and `search status` says so; a model change re-embeds and never mixes; the
  **scripted embedder makes hybrid beat lexical on a fixture** (a query of synonyms sharing
  no token, which lexical returns nothing for) so the feature has a test that fails
  without it.
- **Recall and latency** are measured, not asserted in unit tests: a `tests/load`-style run
  of the exact scan at 10^3 to 10^6 chunks on each store (the threshold of §5.2), and, for
  the accelerator when built, its recall at k against the exact result.
- **No sleeps** (`TestTestsNeverSleep`): the service's loop takes its waits from the
  injected clock and timers, as `schedules` does.

## 9. The settings and the words

A new section `embedding` (see §11 on module shape) with tagged keys,
and their words in `catalog/settings_schema_text.go`:

| Key | Scope | Meaning |
|---|---|---|
| `embedding.model` | env, app | A `domain.ModelConfig` as `model.<role>` is (`domain/settings.go:53`; role `embedding`): provider record, model, API (`chat`), base URL, key, limits, a stated price. Any model is allowed. The words say plainly: **the provider receives the text of every chunk, redacted when a detector ran and whole when none did**; the node status says which model and whether it is hosted. Point it at a local or self-hosted endpoint, or a provider you trust with personal data, for private content |
| `embedding.dimensions` | app | Ask a model that supports it for shorter vectors; part of the model id |
| `embedding.max_micros_per_day`, `max_tokens_per_day` | app | The caps of §4.4; 0 is no cap, stated |
| `embedding.batch` | env | Chunks per call, default 64 |
| `embedding.weights` | app | Fusion weights, default `[1, 1]` |
| `embedding.require_redaction` | env, app | On the embedding model's own record, per endpoint or provider (ruling D10): when true, a chunk is sent only after a detector ran over it, and indexing pauses otherwise. Default false; some providers (Bedrock) are trusted with personal data |

Role-level model records already merge, override per environment and redact secrets
(`docs/configuration-model.md`); no new mechanism. A bundle's `uses` says *what* searches
by meaning (a kind's `search: 'hybrid'`, memory's `search: true`); the environment's settings
say *with which model and at what cost*, so an app that declares hybrid on a node with no
embedding model still works lexically, and the same bundle moves between a laptop on Ollama
and a fleet on a hosted model without a change.

## 10. The local path (Ollama)

The owner's machine runs Ollama at `localhost:11434/v1` (`CLAUDE.md`, Housekeeping), which
serves `POST /v1/embeddings` in OpenAI's shape. The dev path needs only an embedding model
pulled (the dev default is `nomic-embed-text` at 768 dimensions, the owner's ruling D11;
`mxbai-embed-large` at 1024 is the larger option and not a dependency of the design) and, in the project's settings,
`model.embedding: {api: chat, base_url: http://localhost:11434/v1, model: nomic-embed-text,
price: {input: 0, output: 0}}`. `arbor dev watch` applies it with `--set`. The local model is
priced at zero as a statement, so `search status` shows tokens and no money. The `chat`
provider's `ListModels` (`model/chat/list.go`) already reaches `/models` on it for the
provider's picker, which is the same endpoint family. The live embedder test of §8 is where
that runs, and **it is the stage's way of exercising a real model for free**, as the Anthropic
tests are the chat path's.

## 11. Module shape

Three ways to hold this, with the one recommended:

1. **A fourth module "search" that owns every vector and imports nothing.** Rejected: it
   would need each source's content and access decision handed in, which is the artifacts
   module's `visible` and memory's filter reimplemented, the two places a leak would live.
2. **Each source module owns its chunks and ranking, over a shared library**
   (recommended): `module/artifacts` and `module/memory` each add the chunk table to their
   store, the pending service to their `Run`, and the hybrid step to their `Search`; the
   code both share is a package that imports nothing of ours, beside `textindex`: `vecindex`
   (a name of intention: chunking at headings and by size, the float32 blob codec, the exact
   cosine over a matrix, RRF) and the embedder contract's types in `domain` (`domain.Embedder`,
   `domain.Embedding`). No module imports another; the root wires **one hook**, `Embed(ctx, app,
   inputs) (vectors, usage, error)`, over `Gateway.Embed`, as it wires quality's `Host`.
   Access, erase, fork, archive and the checker stay where they already are for the source.
3. **Do it all inside the artifacts module and make memory notes artifacts.** Rejected: it
   changes memory's model to save a table.

The section of §9 belongs to whichever module owns the service; with two owners it
is a **kernel section** like the HTTP endpoints and schedules (`CLAUDE.md`, "Resource
modules"): `embedding.*` is read by both and by the gateway's hook.

## 12. Pluggable seams (the owner's requirement, 2026-12-26)

The owner wants an embedder of Arbor to bring their own search backend or encryption, the way
`WithAuthenticator` brings an authenticator. Three seams, in the order of how often they
will be replaced. Each is an interface, has a contract suite a backend must pass, an
in-memory implementation and a built-in default; a `With…` option on the root replaces it
(`arbor.WithEmbedder`, `WithRetriever`, `WithFuser`; the root is not an extension point for
anything else, `CLAUDE.md`, and these are the declared exceptions, like `WithToolSearcher`).

### 12.1 The interfaces, and where they live

All three are **in `domain`**, because they are abstractions the modules consume and a
backend implements, and `domain` imports nothing of ours (the rule that put `Authenticator`
and `ToolSearcher` there). The modules stay `domain`-and-`module` only. Implementations live
in their own packages: the gateway's embedder in `model/`, the built-in retriever in the
modules' stores.

1. **`domain.Embedder`**: `Embed(ctx, EmbedRequest{Inputs, Kind: query|document, Dimensions})
   (EmbedResult{Vectors, Model, Dim, Usage, Cost}, error)`. The default is the gateway's
   (`Gateway.Embed`, E1: admission, breaker, price). A bring-your-own embedder is any Go value
   implementing it (a local ONNX model, a vendor SDK, Bedrock's `InvokeModel`) and **replaces
   the gateway for embeddings only**; chat is untouched. `Kind` exists because several models
   embed queries and documents differently. Contract suite `domain/embedtest`: order and
   length preserved, stable dimension, over-long and empty input refused as `req.invalid`,
   usage reported, a cancelled context refused as `unavailable`.
2. **`domain.Retriever`** (the index and search backend). Two halves, so a hosted backend
   that embeds on its own (Bedrock Knowledge Bases, Pinecone's integrated inference) can skip
   the `Embedder`:
   - *Write:* `Upsert(ctx, Namespace, []Doc{ID, Text, Vector?, Meta})`, `Delete(ctx,
     Namespace, ids | filter)`, `Count`, idempotent on `(Namespace, ID, ContentHash)`.
   - *Read:* `Search(ctx, Query{Namespace, Text, Vector?, K, Filter, Mode}) ([]Match{ID,
     Score, Rank}, error)` where `Mode` is `lexical | vector | hybrid` and `Caps() Capabilities{
     Lexical, Vector, Hybrid, TextIn, VectorIn bool}` tells the module what the backend does
     itself. A backend that is vector-only gets the module's own BM25 and fusion; one that is
     hybrid returns a fused list and the module skips fusion.
   - The module keeps the source of truth (text, refs, the access decision) and sends the
     backend **ids and vectors, never what the module cannot recompute**; a backend is an
     *index*, rebuildable from the source by a backfill (§4.3).
   Implementations: **`vecindex.Local`**, the built-in (§5: blobs in the module's store, exact
   cosine in the node, per-scope cache); **`memory`**, the in-memory one every abstraction
   needs, with failure modes (`Unavailable`, `FailNext`, a write applied with the reply lost);
   and, built by their owners and not by Arbor in this stage, adapters for pgvector,
   OpenSearch, Pinecone, a Bedrock knowledge base. Arbor ships no adapter beyond the default
   until one is asked for, and an adapter lives outside the module (its own package or
   repository; module and store packages stay `domain`-only).
3. **`domain.Fuser`**: `Fuse(lists []RankedList, weights []float64, k int) []Match`, pure and
   deterministic. Default RRF (§7.1). Replaceable for weighted-sum, a learned fuser, or a
   re-ranker step (§7.1 left that out; this is its seam: a `Fuser` may call a model, so it
   takes a context and may fail, and a failure falls back to the default RRF). Contract suite
   `domain/fusetest`: order within a list preserved, determinism, a chunk in both lists
   outranks its place in either, `k` and empty lists.

**Contract suites in the shape of `coordtest` and `auth/authtest`:** a suite is a function
`Run(t, Harness)`, the harness builds a fresh implementation (and, for a backend, a way to
seed and inspect), and the in-memory one and the built-in one run it in the unit suite; an
adapter's owner runs the same call against their backend, so "passes the suite" is the
definition of a conforming backend. `domain/retrievertest` (the retriever's: §12.2),
`domain/embedtest`, `domain/fusetest`. The built-in's own store contract (`storetest`, §8)
remains for the tables behind it.

### 12.2 Access control and partition scoping, whatever the backend

**Arbor decides, and the backend is never trusted to.** Both options, and the rule:

- **Namespaces carry the hard boundary.** The module addresses a backend by a namespace it
  derives, `<app>/<partition>/<kind>` (the partition is the tenant, `docs/2026-11-07-design-
  placement.md`), never by anything the caller supplies. A query reaches only the namespaces
  of the caller's resolved scopes (`readKeys`, `treeKeys`, §7.2); a participant or an agent
  cannot name another.
- **Filters pass down as an optimisation, never as the guarantee.** A `Filter` (scope,
  owner, session) is handed to the backend to narrow work. After the result returns, the module
  **re-checks every match through the source's own `visible` decision** and drops what the
  caller may not read, exactly as the lexical hits are checked (`search.go:208-212`). A
  backend that ignores or mis-implements the filter then costs recall, never a leak: the
  leaked hit is dropped before it is read. The same step discards matches whose source no
  longer exists (an index that lags a delete).
- **The contract suite proves both halves.** `retrievertest` seeds two namespaces and a
  filtered scope; it asserts that a search in one namespace returns nothing of the other, that
  a `Filter` is honoured (a conforming backend must not return a non-matching row, so the
  re-check is defence, not repair), that `Delete` by source leaves nothing searchable, that
  an upsert of the same hash is idempotent, and that a result names only ids it was given.
  An adapter that fails the filter test may still be used where the owner accepts the cost
  of the re-check (it declares `Caps.Filter: false` and the module over-fetches `4k` and
  filters itself, with the recall caveat in the reply's `mode`).
- Erase and purge are unchanged in intent: they call `Delete` on the namespaces of the
  partition and the consistency checker (`usecase/check.go`) gains a **count compare**
  (`Count` against the source's chunk rows) as its residue check for an external index. An
  erase that cannot reach the backend leaves the call a retryable `unavailable` with the
  residue named, never silently complete.

### 12.3 Encryption when the backend is external

§6's two modes decide what a plugged backend may hold. The sealed mode (no detector ran) holds
**only for the built-in retriever**: a pgvector index, an OpenSearch domain or Pinecone must see
floats to compute distance. The redacted mode (ruling D7) changes that: an index made from
redacted text is stored clear by design, so a pgvector column or an external backend is
**usable on a redacted index**, with its own at-rest encryption and access control, and the
backend receives markers where identifiers were. What the backend receives is stated by the
system:

- `Retriever.Caps().Encryption` is one of `node` (the node searches over decrypted vectors:
  the built-in, sealed mode), `backend` (the backend holds the vectors clear and its own
  at-rest encryption and access control, the usual managed-service case) or `bring-your-own`
  (the backend takes a key handle from the embedder's KMS, a vendor's client-side scheme).
  Arbor does not claim for a plugged backend what only the node can prove.
- **The refusal narrows to the unredacted index.** When content encryption is on and the
  retriever's `Caps.Encryption` is not `node`, the node refuses to start (or refuses the app's
  declaration, `conflict.search_backend_clear`) **only if no detector ran**, since then the
  backend would hold vectors of unredacted text in clear. With a detector configured there is
  no refusal; the status reports "redacted, clear, on <backend>". A deployment that wants an
  unredacted index in a clear backend anyway names the exception (`embedding.
  allow_clear_backend: true`, naming the backend, so the record of the decision is the
  setting). There is no silent downgrade.
- What goes to a plugged backend is minimal: **ids, vectors and filters**, plus text only for a
  backend whose `Caps.TextIn` is true (a lexical or integrated-inference one), and then the
  **redacted** text; the setting's words say that the backend and the embedder (if hosted) each
  receive content. Never the source's access metadata beyond the namespace and filter keys.
- A **bring-your-own encryption** is one layer up: the content-encryption brief makes the
  key source and the cipher pluggable (`WithContentKeySource`, `WithContentCipher`, its
  Decision 10), and this brief requires only that the sealed mode's chunk tables go through
  the codec (§6), so a plugged key provider reaches vectors the same as text.

### 12.4 The three-technologies rule

`CLAUDE.md`: "Three technologies, no more: the coordination store, `EphemeralStore`,
`ArtifactStore`." The reconciliation: **the rule governs what Arbor ships and depends on**,
and it holds. Arbor's default retriever lives on the coordination store's tables (blobs and
Go), so a node with the three technologies has hybrid search and **imports no vector
database client**; `internal/boundaries` gains a test (like `TestDockerClientStaysApart`) that
no package under `module/` or `store/` imports a vector backend's client, and an adapter
sits outside them. A plugged backend is **the embedder's own dependency and the embedder's
operational burden**: Arbor defines the seam and the proof (the suite), not the service. The
fourth technology is therefore never required, and never banned from being supplied; the
extension point is in the `domain` interface, the adapter in the embedder's binary.

### 12.5 What stays unpluggable

Chunking (a function of the source's structure, in `vecindex`; a backend with its own chunker
takes `TextIn` and gets whole sources, accepting hits at its granularity, mapped back to
sections by the module through the ref), the access decision, the fallback ladder (§7.4: a
backend that errors is the "embedder unavailable" rung) and cost accounting are Arbor's.

## 13. Build waves

Sized S (a day or less), M (two or three days), L (about a week). Each leaves the tests
green and the lexical behaviour unchanged. E1 and E2 can run in parallel.

| Wave | What | Size | Tests it needs |
|---|---|---|---|
| **E1** | `domain.Embedder` and its suite `embedtest`, the `arbor.WithEmbedder` option, `model.Embedder` (a provider's optional face), `chat.Provider.Embed` over `POST /embeddings` with batch, dimensions and usage; `Gateway.Embed` (resolve, admission, breaker, price, spans, the cost on the response); `scripted` embedder with faults | **M** | the embedder contract on scripted and chat (an `httptest` server of OpenAI's shape); gateway tests for fallback, breaker open, throttle, budget hold and pricing of an embedding call; the live Ollama test behind `tooltest` |
| **E2** | `vecindex`: chunker, float32 blob codec, exact cosine over a matrix with a filter; `domain.Fuser`, `fusetest` and RRF as its default; `domain.Retriever`, `retrievertest` (isolation, filter, delete, idempotence), the in-memory retriever and `arbor.WithRetriever`/`WithFuser` | **M** | property tests on RRF and the codec round trip; chunker golden files over the docs of the repo; a benchmark of the scan at the sizes of §5.2 |
| **E3** | The artifacts module over the `Retriever` seam (the built-in is the chunk table below; the module re-checks every match through `visible` whatever the backend): chunk table and store (memory, SQLite, Postgres) with `storetest`; chunks replaced on write in the same transaction; the pending service under a lease; each chunk cut from the source, then redacted by the configured `domain.PIIDetector` (the interface and `NoPII` from content-encryption C11; a first slice of it may land alone) before it is embedded or indexed, the row recording the mode and detector; the vector cache; hybrid in `Search`, `mode` and the fallback ladder; the `hybrid-is-lexical` lint warning retired and its test changed with a note | **L** | the chunk contract on three stores with faults; the lease and retry tests on the injected clock; the access-equals-lexical test; hybrid beats lexical on the synonym fixture; model change re-embeds, never mixes; the integration run on Postgres, since a store changes (a dispatched integration run, `CLAUDE.md`) |
| **E4** | Cost and settings: `embedding.*` keys with tags and words, the usage table, the daily caps (app only; the usage row per (app, partition, day); a cap pauses indexing, search keeps working), `embedding.require_redaction`, `ToolCall.ReportCost` for a query, `search status` reporting the mode | **M** | the settings walk test (`TestTheConfigurationWalks`); cap pauses and resumes at the day's rollover on the clock; unpriced model counts tokens; usage row per app and partition |
| **E5** | The surface: agent tool `mode`, HTTP route, `@arbor/client`, CLI `search status|reindex`, SDK typing (`search: 'hybrid'` no longer warns), the docs page and the permission recipe lines (`cli/init.go`, `docs/agent.md`), a handoff note for the console under `docs/console-handoff/` | **M** | CLI surface tests (`agent_surface_test.go`, `--json`, `--yes` on `reindex`); route table and client route test; the docs search finds the page |
| **E6** | Memory: chunk table and store on the same pattern, `search_notes`, `uses.memory.search`, the working-memory index's pointer to it | **M** | as E3 on memory's three stores and `storetest`; the note filter's scopes equal the lexical's |
| **E7** | The bundle's reference files: the docs table keyed by build hash, embedded at the first hybrid query or at publish, shared across sessions | **S** | one embed per build hash across sessions; a new build re-embeds only changed files (the content hash) |
| **E8** | A reference adapter proving the seam outside the module (a pgvector retriever, in its own package, tests under `tooltest` where the extension exists), the boundaries test of §12.4, the `Caps.Encryption` start-up check of §12.3, refusing only an unredacted index. Content encryption joins: the chunk tables' vector columns on the codec's field list and honesty test, classed by index mode (when that design is built, or in it) | **S**, inside that row | the codec's wrapped contract suites include the chunk stores; a test that a sealed-mode vector is not the plaintext blob and a redacted-mode row holds no planted identifier |
| **E9** (only if measured) | An accelerator: pgvector HNSW behind the interface where the extension is present; or an in-memory HNSW | **L** | recall at k against the exact result, on a scope of the measured threshold; skipped by `tooltest` where the extension is absent, failing where CI names it |

A thin vertical slice for a first live look: E1, E2 and E3 for a single kind on SQLite and
the memory store, with Ollama, is about a week and answers whether hybrid pays on the owner's
own artifacts before E4 to E7 are spent.

## 14. Left out, by choice

- **Session history** and the ledger (§3.1), and embeddings of tool descriptions (the seam
  exists).
- **A re-ranker** and an LLM-written chunk context (contextual retrieval's model step); both
  are measured additions for after a baseline.
- **pgvector, sqlite-vec and an external vector database** in the first build (§5); the
  accelerator is E9 if the numbers ask for it.
- **Image, audio and file embeddings.** The chat attachments design is its own work; a
  multimodal embedding of an attachment is a source it can add once chunks have a ref
  scheme (this design's refs are source-agnostic for that reason).
- **Cross-app and cross-partition search.** A query is one app and the caller's own scopes.
- **Per-field weights, query expansion, a relevance feedback loop** and learning the fusion
  weights from the evals; the quality module's benchmarks are the place to measure them.
- **A non-chat embedding API** (Anthropic has none; a provider with a native, non-OpenAI
  embedding wire, such as Bedrock's `InvokeModel`, would be a new API kind registered like
  the others, `providers.Register`, when needed).
- **Persisting the lexical index.** §6: it is derived and in memory by design.
- **Unredacted clear vectors** (`embedding.store_clear`, the first draft's option B): dropped by ruling D7; a clear index is a redacted one.
- **A detector of sensitive facts.** §6: detectors catch identifiers; sealing, or an external system, is the answer for facts.

## 15. Questions, answered 2026-12-26

1. **D2/D3:** exact search in Go with blobs, accelerator later, not pgvector first. No ruling
   was asked; it stands as written, and ruling D7 makes pgvector and external backends usable
   later on a redacted index (§6, §12.3).
2. **D4:** *answered (ruling D7).* The index holds redacted text and is stored clear only when
   a detector ran, else sealed and searched in memory; no blanket `store_clear`; the node
   status reports the mode.
3. **D5:** *answered (ruling D8).* `search_notes` ships in stage two, after artifacts (E6).
4. **D6:** *answered (ruling D9).* App caps only; usage recorded per (app, partition, day) so
   a per-partition cap can come later; a cap pauses indexing and search keeps working.
5. **Disclosure:** *answered (ruling D10).* Any model is allowed, said plainly in the
   settings' words and the node status; refusing a hosted model is not the rule. "Require
   redaction before sending" is opt-in per embedding endpoint or provider.
6. **Dev model:** *answered (ruling D11).* `nomic-embed-text` through Ollama; nothing shipped
   in `price/builtin.yaml` until one is chosen.

## 16. Prior art read for this design

pgvector's HNSW and IVFFlat indexes (build time, memory, recall, the filtered-query caveat
and iterative scan), sqlite-vec, reciprocal rank fusion (Cormack, Clarke and Büttcher 2009;
its adoption in Elasticsearch, OpenSearch, Azure AI Search and Weaviate), LlamaIndex's
retrievers (`QueryFusionRetriever`, sentence-window and auto-merging parents, rerank
postprocessors) and LangChain's (`EnsembleRetriever`, `ParentDocumentRetriever`,
`MultiVectorRetriever`), Anthropic's contextual retrieval (a model-written context per chunk,
contextual embeddings plus contextual BM25, then a reranker) and the embedding-inversion
literature (Vec2Text and its successors). Claims about these are from the author's reading of
them and not re-verified for this brief; the build's first task, E2, is to measure rather than
assume.

## 17. Built (E1)

Wave E1 is built (2027-01-02): the embedder and its seam, the gateway's `Embed`, the chat
provider's `/embeddings`, the scripted embedder. It touches no module, no settings and no
search; those are E3 to E7. What exists, and where it differs from the brief above (where they
disagree, the code wins):

- **`domain.Embedder`** (`domain/embedder.go`): `Embed(ctx, EmbedRequest{Inputs, Kind,
  Dimensions}) (EmbedResult{Vectors, Model, Dim, Usage, Cost}, error)`, as §12.1 has it, with
  `EmbedKind` (`document`, the default, and `query`), `MaxEmbedInputs` 2048 (OpenAI's bound; a
  caller batches), `EmbedRequest.Validate` (no inputs, a blank input, too many, an unknown kind,
  negative dimensions: `req.invalid` with the field in each detail) and `EmbedResult.Check`
  with `CheckEmbedding` (a vector an input, none empty, one width, the width asked for, every
  value finite), which a bring-your-own embedder's consumer and the gateway both use. The
  brief did not say a blank (whitespace-only) input is refused; it is, since a blank chunk has
  no meaning.
- **`domain/embedtest`** is the contract, `Run(t, build)` over a `Harness` (the embedder, its
  dimension, whether it is deterministic, a `Dimensions` it honours, a `Long` input it must
  refuse with the `LongLimit` its reason names): order and length, a stable stated dimension
  and the model named, both kinds, dimensions honoured, usage reported, nothing to embed
  refused as `req.invalid`, an over-long input refused naming the limit, a done context
  `unavailable`. It runs on the scripted embedder directly, on the gateway's embedder over the
  scripted provider and over the chat provider against an `httptest` server of OpenAI's shape,
  and on Ollama (`model/chat/embed_live_test.go`).
- **`arbor.WithEmbedder`** sets `Deps.Embedder`, which the node holds as **`App.Embedder`**
  (nil when none was given). The brief made the gateway's embedder the default; the root does
  **not** build it, because it needs an app's embedding policy (its candidates, its
  credentials, its price), and those are the `embedding.*` settings of E4. Until then a
  caller that wants the gateway's makes one with `gateway.NewEmbedder`.
- **`model.Embedder`** (`model/embed.go`) is the provider's optional face:
  `Embed(ctx, model.EmbedRequest) (*model.EmbedResponse, error)`. The request has the model, the
  inputs, the kind, the dimensions, the candidate's options and the credentials' context; the
  response the vectors, the model that answered, the usage and the provider's reported cost,
  and, set by the gateway, what served, the attempts, the cost and the candidates passed over.
  It is a face found by assertion and not a field of `model.Capabilities`.
- **`chat.Provider.Embed`** (`model/chat/embed.go`) is `POST {base_url}/embeddings` on the SDK's
  embedding service, built as the chat call is (no environment, no retries, the same request
  options, trace propagation, error classification through one shared `reply2xx`): the batch
  in one request as a list of strings, `encoding_format: float`, `dimensions` only when asked,
  the candidate's options laid over the body, usage from `prompt_tokens`, a gateway's cost
  header. The reply is checked for the shape before it is trusted (a vector at each index
  however the server ordered them, none repeated, each a list of numbers) and is `malformed`
  otherwise. **`Kind` is not sent:** the wire has no field for it. Models that want a
  prefix on a query and on a document (nomic-embed-text's `search_query: ` and `search_document: `)
  are therefore embedded without it; where the prefix belongs (the candidate's options cannot
  carry it, it is text) is for E4's settings or E3, and the live test adds the prefixes itself.
  The `responses` provider, whose API has the same endpoint, is not given the face; Anthropic's
  API has none.
- **`Gateway.Embed(ctx, policy, model.EmbedRequest) (*model.EmbedResponse, error)`** reuses
  `call.run` and `candidate`, so resolution (scoped providers and their credentials), the
  budget hold, admission, the breaker (one circuit for chat and embedding on an endpoint and
  model), retries with backoff, rate-limit throttling and the fallback list are the chat
  call's code and not a copy. What is new: a candidate whose provider has no embedding face is
  passed over as `invalid` before anything is asked of it; an answer is held to the request
  with `CheckEmbedding` and is `malformed` (retried, then passed over) when it does not fit;
  one `arbor.llm.embed` span an attempt, with the chat span's attributes (`llm.finish` is
  left off, an embedding does not finish for a reason); the same `arbor.llm.calls`,
  `arbor.llm.cost_micros` and `arbor.llm.unpriced` counters. Not recorded: the tokens and
  latency series, which the loop writes for a model call and the gateway does not. A call is
  priced as any call is: the provider's figure, else the candidate's stated `price` (a local
  model at `input: 0, output: 0` is zero and said to be; a stated price needs both, as
  settings already require), else the sheet at the **input rate** with no new price field,
  else unpriced, which is not zero. Nothing is added to `price/builtin.yaml` (ruling D11).
  The failure of a call no candidate served is `*Exhausted`, as for a generation; the request
  it refuses before any candidate (no policy, an invalid request) is `invalid`, and a done
  context is its own error.
- **`gateway.NewEmbedder(gateway, policy, credentials)`** is the gateway's `domain.Embedder`,
  `Gateway.Embed` in the domain's codes: a request a model refuses (`invalid`,
  `context_length`, `content_filter`) is `req.invalid` in the model's words, a spent budget
  `limit.budget`, a rate limit that named its wait `limit.rate`, a done context and every
  other failure `unavailable`. The brief had the `Gateway.Embed` itself return the domain's
  result; the split keeps the gateway's own types (`Exhausted`, fallbacks) for the tests and
  the spans, and gives the domain an error it can branch on to fall back to BM25.
- **`scripted.Embedder`** (`model/scripted/embed.go`) is `domain.Embedder` with the faults:
  `scripted.Vector(text, dim)` (a hashed bag of words to a unit vector, 32 wide by default),
  `Fix` (chosen vectors), `SetDim`, `SetMaxChars` (a limit to refuse past), `WrongDim`,
  `FailNext(n, err)` and `FailWhen(fn)` (an error as given: a refusal, unavailable, a rate
  limit), `Requests`. `scripted.Provider.Embed` is the same script as a `model.Embedder`
  (`SetEmbedder`, `EmbedRequests`), so it runs under the real gateway. The brief's "a timeout
  by an injected clock" is not built: a hang is a test's own provider (the gateway tests block
  a call on its context).
- **`tooltest`** knows `ollama` (the executable, as `docker` is: the test asks the server and
  the model itself). `model/chat`'s `TestOllamaEmbedsWithNomic` needs a server at
  `OLLAMA_HOST` (default `localhost:11434`) with `nomic-embed-text` pulled, skips where either
  is absent and fails where `ollama` is in `ARBOR_REQUIRE_TOOLS`. No CI job names `ollama`,
  so the must-tools action has no probe for it, as for `docker`. **It did not run on the
  builder's machine**: the server answered and the model was not pulled. Ollama's own error
  bodies for a model not pulled (404) and for an input past the context (400, "input after
  truncation exceeds maximum context length") were read from the running server and are cases
  of the chat provider's classification tests. Whether Ollama refuses or truncates an over-long
  input for nomic is its setting and not verified, so the live harness states no `Long`.
