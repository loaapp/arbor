# Content encryption

Type: design. Status: accepted, 2026-12-26 (the owner's rulings D1 to D6 are folded in, listed under "Decided" below). Not built. Size: **L** (eleven waves, C1 to C11, §15). Public specs only.

The roadmap row "Content encryption" (P1, owner 2026-10-02, reaffirmed 2026-11-08) asks for a codec over the stores that encodes the content columns and nothing else, with the field list as the thing to get right once. This is that brief. It was written from a survey of every persisted column and every seam content crosses (Appendix A and B, checked against the code at `aa9dab4`; §16 lists where the survey was wrong) and from the coordinator's recommended rulings, which it follows except where the code showed a better way (each departure is named in its decision and collected in §17). Where this document and the code disagree, the code wins.

§1 is what the thing protects and what it does not. §2 what already exists. §3 the sealed form and the two ideas everything rests on (a clear head and a sealed rest; a scope per session). §4 to §14A are the twelve decisions, each with a recommendation, the alternatives and what they cost. §15 the build waves. §16 what the survey got wrong. §17 what departs from the coordinator's rulings. §18 what is left out. Appendix A is the field list by store; Appendix B the SQL that reads inside a content column and what each becomes; Appendix C the kernel's 45 methods classed.

## Decided, 2026-12-26 (owner)

The owner ruled on this brief's open questions. These win over anything below; where a section differs, the section has been changed to match.

- **D1, key scope.** One key per (app, partition); app-wide content is sealed under the app's key (§4).
- **D2, dedupe.** Random AES-256-GCM everywhere, no AES-SIV and no Tink. A keyed HMAC of the plaintext under the partition's MAC key is stored beside the envelope and serves dedupe, fork sharing and the garbage rule; the same keyed digest names ArtifactStore refs and state hashes; `_blob_put`, `commit_step` and `import_session` take the digest from Go (§6). This changes statements in `store/postgres/sql/002_procs.sql`, so the plan survey's pins move and the whole grid runs (`scripts/plan-survey.sh 40m grid`) before that wave's pull request.
- **D3, fork ids.** Rewrite in Go at fork time. A rewritten row gets a new digest, which is accepted. A fork may be made asynchronous if it is ever needed; seconds is fine (§8).
- **D4, the kernel change.** `StepCommit`, `TurnStep` and every content write path carry `SessionID` and the scope `{app, partition}`; the store refuses a scope that does not match the session row; there is no session-to-partition cache (§3.3).
- **D5, clear fields and the PII detector.** `external_id`, labels, instance keys and memory note keys stay clear by rule (a key may refer to personal data but does not hold it; bodies are sealed). On top of that, a pluggable PII detector: a flagged value is sealed and looked up by keyed digest; the built-in default flags nothing (§14A).
- **D6, uploads.** Sealed under the partition's key by default; a per-app setting seals an upload under the uploader's participant key (§11).

Two rulings of the embeddings brief reach this one: D7 (the search index holds redacted text, stored clear only when a detector ran, else sealed; §11, §14A) and D10 (a hosted embedding model may be sent content; "require redaction before sending" is an opt-in setting per endpoint).

## 1. What this protects, and what it does not

The goal is **content at rest, and in the ephemeral store, under a key the database does not hold**. Someone with a copy of the Postgres volume, a backup, the Redis memory, the S3 bucket or an archive file, and without the root key (`--master-key-ref`, or an embedder's key service), reads ids, kinds, positions, statuses, timestamps, costs and labels, and no user text, no model text, no tool result, no state, no memory note, no document. Destroying a partition's key makes what it sealed unreadable everywhere it was copied, backups and archives included: that is what makes erase real (`usecase/erase_partition.go` step 4 already destroys the key; today nothing is sealed under it but secrets).

It does not protect against: a node's own process (the key and the plaintext are in its memory, and so are the search index and the context caches); an operator who can call the API as an operator; someone who can **write** to the database and wants to move ciphertext between rows of one partition (§5 weighs this); the outbound webhook, which leaves the node by design; telemetry in `content` mode, an explicit opt-out (§14); the coding module's worktrees and process output on disk (volume encryption); the catalog (the author's code and prompts, not tenant content); and what a person writes into a **control** field (a label, an external id, a note key): Appendix A says which fields are control and why, and the docs tell authors never to put personal data there (the PII detector of §14A is an optional guard on those fields).

## 2. What exists

- `domain.Cipher` (`domain/cipher.go`): `Encrypt` and `Decrypt` by `ScopeKey` and an id bound as associated data, over `domain.Envelope{KeyID, Version, Data}`. `domain.Destroyer` destroys a scope's keys. `ScopeKey` kinds are `env`, `app/<app>`, `app/<app>/partition/<key>` and `app/<app>/participant/<subject>`; there is **no placement kind**.
- `secrets.EnvelopeCipher` (`secrets/envelope.go`): AES-256-GCM, a random key per scope wrapped by its parent's (partition under app under environment under the root from `--master-key-ref`), `Rotate` keeping old versions readable, `Destroy` as erase, unwrapped keys held `DefaultKeyTTL` (a minute). It builds an AES block and a GCM per call, which costs about 300 ns (§10).
- Erase by key destruction is built for secrets and keys (`ScopeEraser`, `usecase/erase_partition.go`, `erase_participant.go`); the archive and the sealed backups are named in its comments as what the destroyed key makes unreadable.
- Placement (`docs/2026-11-07-design-placement.md`): an id carries its placement; the placer maps `(app, partition)` to it and the default maps by app. `store/routed` is the stateless decorator in whose shape the codec is built; `internal/boundaries` classes every kernel method (`kernelClasses`).
- Fork rekeys on read: `domain.ForkRekey{IDs, Through}` and `ComposeForkIDs` already say, in Go, that a row at or before the fork point is read with the origin's ids rewritten. SQL does it today in views (`turn_step_read`, `outbox_read`) and eagerly in `fork_session`.

## 3. The shape

### 3.1 The sealed form: self-describing

**Every sealed value names its own key** (the owner's question, 2026-12-26: "can't we make the payloads and envelope with their own pointer to the key?" Yes, and this is how). A sealed value is text, so it fits every column the content sits in (`text`, `jsonb`, a Redis field): 

`enc1.<alg>.<keyid>.<nonce‖ciphertext‖tag, base64url>`

where `enc1` is the format version, `alg` the algorithm (`g` AES-256-GCM random, `c` chunked stream for blobs, also AES-GCM with random nonces; an embedder's cipher names itself, §13), and `keyid` the key's id in the hierarchy, `<scope>#v<n>` (percent-encoded). In a `jsonb` column it is a JSON string. A reader needs nothing but the value and the key service: it finds the scope and version in the value, unwraps that key, and opens. It never derives a key from the row's session, so a ciphertext is **portable inside its scope**: SQL copies it across rows, columns and sessions (the binder's copy, a fork's copy, the memory module's `CopySession`) and it still opens. The associated data is the scope (taken from the key id), the key version and the column's class (§5), so a value that is copied into another class or another tenant's key does not open.

Because the value names its scope, a reader must not take the scope on trust where it knows better: every row of a session carries the session's scope (§3.3), and the decorator checks that the value's scope equals the row's and refuses `internal.content_scope` otherwise. Without that check a database writer could paste tenant B's valid ciphertext into tenant A's row and the node would open it as B's. The scope comes from the row, never from a cache.

The overhead is the prefix, the key id, a 12-byte nonce and a 16-byte tag: about 60 to 90 bytes a value. On a per-token stream fragment of a few bytes that is a memory cost, bounded by the stream's cap; a compact key handle (a short digest of the key id, resolved through the keys the node has loaded) is a later optimisation of the stream form only.

### 3.2 A clear head and a sealed rest

Postgres procedures read inside payloads (Appendix B): the binder reads a heard entry's `type` and a fact's `role`; closing a session reads a terminate's `reason`; an outcome's `status` is read and copied; a fork reads events' `child`, `agent_id` and `retry_at`; the session's start reads `params.uses`. A decorator above the store cannot satisfy them with sealed payloads, and rewriting the fourteen call sites of the stream procedures would move every plan the survey pins.

So a payload is stored as `{<members SQL reads, in clear>, "$enc": "<sealed rest>"}`, where the members that stay clear are named by a **policy table**, per record and kind, in `domain` and pinned by tests (Appendix A.2). A kind whose payload nothing reads inside is sealed whole as one JSON string; a kind that is wholly control (a spawn event, a park) is stored clear. A member sealed in place (`successor.params`) is a policy path. The decorator parses a payload only for kinds whose policy has a head, so the common payloads (a user's text, a tool's result, the model's items) are sealed with no parse. This replaces the coordinator's "clear columns precomputed at write" (§7 says why).

### 3.3 The scope of a session

`domain.ContentScope(Session)` is the scope a session's content is sealed under: an import's `OriginApp`/`OriginPartition` when set (so destroying the origin partition's key shreds its imports too, which `erase_partition.go` already finds by origin), else `app/<app>/partition/<partition>` for a session with a partition, else `app/<app>`. Fork and successor keep their origin's app and partition, so their scope is the origin's: a fork may share ciphertext with its origin.

How a **write** and a **read** learn it (owner, D4, 2026-12-26: no cache). Every call that writes content carries the session's id and its scope `{app, partition}`. `domain.StepCommit` and `domain.TurnStep` gain `SessionID` and the scope pair (the runtime holds the agent, and the agent its session), and so does every other content write path: a message insert, an event append, a session's creation, a join, an import, a send's body. The store compares the pair with the session row's `app`, `partition` and origin, inside the transaction that writes, and refuses a mismatch (`conflict.content_scope`; a `StepCommit` whose `SessionID` is not its agent's is refused too), with a contract test on every store. The content-bearing rows carry the session's scope as columns written with them (denormalised: the owner's rule is to store what can be precomputed; the schemas are created fresh, so the three stores' CREATEs and the schema check move together), so a read learns the scope from the row it reads, and a call that names only an agent or a binding (`CommitStep`, `LoadSteps`) needs no lookup and no round trip. There is no session-to-partition cache: the decorator holds no state, and a wrong scope is refused by the store, not guessed by the codec.

Content that belongs to no session sits in the scope its owner names: a memory note of a partition or the app, an artifacts-module document, a quality case or benchmark, a module's home (`quality~<app>~prefixes`, `artifacts~<app>~p~<partition>`, `artifacts~<app>~app`): `app/<app>/partition/<p>` or `app/<app>`, parsed from the home or carried by the row.

## 4. Decision 1: the key is per (app, partition)

**Decided (owner, 2026-12-26, D1; the coordinator's ruling 1).** Content is sealed under a data key at the secret plane's existing scope `app/<app>/partition/<key>`, wrapped by the app's key, wrapped by the environment's, wrapped by the root; app-level content and a session with no partition use `app/<app>`. No new scope kind; the keys are made lazily on first write (`PutIf`: one winner on a race, as `makeKey` does).

Why not per placement, as the roadmap says: the default placer places by app, so a placement key is an app key, and erasing one partition would be a purge with no shredding (a backup of the partition stays readable). The placement design's "the partition is the tenant" is what the erase use case already acts on; the key follows the erasure unit. A fleet that places by partition gets the same key by construction.

Alternatives. *Per app*: simpler, no per-tenant erase. *Per session*: shreds one session, but a fork must re-seal everything, the key count follows the session count (millions), and a partition erase would destroy N keys. *Per participant*: Decision 8 on uploads.

Cost. One key record per partition in the secret plane (about 150 bytes); a node unwraps a partition's key once per `DefaultKeyTTL` (a secret-plane read, one per active partition per node per minute); the unwrapped key is held as a ready `cipher.AEAD`, not rebuilt per call. A destroy on another node reaches a cache within the TTL, or at once through the plane's watch (`EnvelopeCipher.Drop`). A write into a partition erased a moment before makes a new key; the old ciphertext stays unreadable (the erase's own sweep and `partition_erasing` already govern stray writes).

## 5. Decision 2: the associated data is the scope and the column's class

**Recommended (ruling 2).** The seal binds the scope, the key's version and a **class** string (`kernel.body`, `kernel.state`, `kernel.params`, `memory.note`, `quality.doc`, …), through `Cipher`'s `id` argument. A row discriminator (the row's id) is added **only where the row is never copied by SQL or moved between columns**: module tables written and read through Go (quality docs by `<table>:<id>`, coding waits, outbound text), and an artifact blob (class plus its ref, which keeps a fork's in-store `Copy` working, Decision 8).

Why not the session id. SQL moves ciphertext between rows and sessions: the binder copies an outbox payload into message rows for each bound actor in `_deliver`; a fork shares step blobs by reference and copies messages, events and agent rows; the memory module's `CopySession` is an `INSERT … SELECT`; blobs are shared across sessions by content. With the session id as associated data every one of those becomes a decrypt and a re-seal, the shared-blob design is gone, and `CommitStep` needs the session read this brief otherwise avoids. The `kernel.body` class is shared by the columns the binder moves a body between (blob, message payload, event payload), for the same reason.

What is lost, honestly. A party who can write the database can move a sealed value between two rows of the same class **in the same partition** (a message's payload onto another message, one session's entries onto another's) and the node will open it. Cross-tenant moves (§3.1's scope check and the tag) and cross-class moves fail. Session-id binding would stop the intra-partition move, but that party can already edit every clear control column (statuses, positions, who a message is to) which has the same effect on behaviour, so the extra binding buys little against someone with write access, and costs the design above. The write-access attacker is outside §1's promise; if the owner wants it inside, the answer is signing the control columns too, a separate and larger project (§18).

## 6. Decision 3: random sealing everywhere, a keyed digest beside the envelope

**Decided (owner, 2026-12-26, D2). This reverses the first draft's recommendation of AES-SIV and follows the coordinator's ruling 3 as written.** Every value is sealed with AES-256-GCM and a random nonce. Wherever the store, a dedupe or the garbage rule must tell that two values are equal, a **keyed digest of the plaintext** is computed in Go and stored beside the envelope: HMAC-SHA-256 under the scope's MAC subkey (`KeySource.Subkey(scope, version, "digest")`), in hex. Equal plaintext in one scope has equal digests and different ciphertext; nothing is equal across scopes; a reader without the key learns nothing of the content from a digest.

What changes in SQL. `ledger_blob.sha` is the keyed digest of the plaintext and stays the primary key, so `ON CONFLICT (sha) DO NOTHING` still keeps one row, a fork still shares by reference and the garbage rule in `_remove_rows` is unchanged. But `_blob_put(p text)` computes the sha in SQL from the text it is handed (`002_procs.sql:346`, `_blob_sha` :377), `commit_step` hashes each outside send's body for it (:3590-3610) and `import_session` hashes the archive's rows (:4735-4895): all three take the digest from Go instead (`_blob_put(sha, p)`; a commit's blob rows and an import's rows carry theirs). The digest travels in the store's command rows, as a fact precomputed on the stored row (CLAUDE.md: a feature is never a field of `domain.Step`). **This changes statements in `store/postgres/sql/002_procs.sql`, so the plan survey's pins move, and the whole grid (`scripts/plan-survey.sh 40m grid`) runs before the pull request of the wave that makes the change (C3)**, beside a dispatched integration run. The SQLite and memory stores take the digest the same way.

Equality elsewhere. The memory module's no-op write check compares a keyed digest of the note's description and body, kept in the note's row beside the sealed text (the module's own table, created fresh), not the sealed text. A message's or an event's payload carries no digest (nothing dedupes it), so equal short messages ("yes") are not visibly equal. The coding module's approval key is a keyed digest (C7). The cipher has two primitives, AES-256-GCM with a random nonce and HMAC-SHA-256: no deterministic mode, no `Mode` argument, no AES-SIV, no Tink.

Under a fork. A value that a fork rewrites (§8) is re-sealed with a new nonce; if its plaintext changed it has a new digest and so a new `ledger_blob` row, and if the rewrite changed nothing the digest is the same and the blob is shared as before. The owner accepts that cost (D3).

**ArtifactStore refs** (the attachments brief, `docs/2026-12-26-design-attachments.md` §10, input 1). `domain.ArtifactRef` is `art_` plus SHA-256 of the plaintext (`domain/artifact.go:24`): the name of an object in S3 and a clear column in `artifacts_version.ref` and in every `arbor.state` note, so it answers "does this tenant hold this file" for anyone who can list names and has the file. **Decided (D2), the same keyed digest as the ledger's:** a ref is `art_` plus HMAC-SHA-256 of the plaintext under the scope's MAC subkey (hex, the same shape and length, so no stored shape changes), and dedupe per home keeps working because the same plaintext in the same scope gives the same ref. The cost is that **callers can no longer compute a ref**: `domain.StateHash` and `StateRef` are called from the runtime, the fork, the import, the quality checks and `domain/check.go` (about twenty sites), and `ArtifactRef` from the stores. They take a `domain.Digester` (`Digest(ctx, scope, data) string`; `domain.PlainDigester` is SHA-256, for an unencrypted node), handed to the runtime and the use cases from the root like the clock. The `arbor.state` note's field is named `sha256` today; it is renamed `digest` in the same change (no alias), with the archive format and the golden file moving together. This is wave C6.

## 7. Decision 4: what SQL reads is kept clear in the head, the projection splits

**Departs from ruling 4 in where the clear field lives.** The coordinator's ruling is new clear columns precomputed at write (`message.heard_kind`, `outbox_event.role`, …), the owner's rule for what can be precomputed. Here SQL already reads the field from the payload, under its name. Keeping those members clear inside the payload (§3.2) means `_binding_types`, `_binding_roles`, `_deliver`, the eight stream-backlog procedures, `outside_since`, `_maybe_close_session`, `_keep_outcome`, `_session_successor_call` and `fork_session` need **no change**, no plan moves, and the SQLite and memory stores, which match in Go (`domain.BindingTypeMatches`, `FactRoleMatches`), read the same members. New columns would change fourteen call sites, the views, the schema in three stores and the survey's pins, for the same information. The members are control vocabulary by construction (a message kind, a role, a status, an end reason, an id), and Appendix A.2 lists each with the kind that carries it. The head is computed when the payload is sealed, which is the precompute.

Specific rulings, each of which the survey left open:

- A payload's `type` (a `heard` entry) and `role` (a participant fact): clear head members of those kinds.
- A terminate's `reason`: clear head member, validated to a bounded string (256 bytes, no newline) at the door; a longer one is refused `req.invalid`. Reason is a code-like vocabulary (`terminated`, `crashed`, an app's own short code), shown in the console and read by the close, so it is control; an app that wants a long explanation puts it in another member, which is sealed.
- An outcome: `status` and `end_reason` clear (they feed `session.outcome`, the listing's filters and `session_app_ended_idx`), `successor.params` sealed in place, `successor.labels` clear (labels are control).
- Events: the head per kind is in Appendix A.2; `agent_id`, `child` and `retry_at` stay clear.
- `session.params`: sealed, with the `uses` member clear (a module-use list from the manifest, read at `002_procs.sql:4906-4915`).
- The session listing's `held` count reads `agent.projection -> 'held'` (`sessionlist.go:63`, `sqlite/sessionlist.go:35-47`). **The projection splits** into a control part and a content part: the stored projection is `{status, phase, held_n, inbox, join, "$enc": <sealed {summary, shown, held[]}>}`. `heldSQL` becomes `coalesce((a.projection->>'held_n')::int, 0) > 0` in both SQL stores; the Go side reassembles. This is the one place a stored fact is added; it is a member of the projection rather than a column because `turn_step.projection` holds the same value and a column on each table would store it twice. `held_n` is computed when the projection is sealed.
- The listing's other reads stay as they are because the fields are control: labels (`@>` and the value search), participants' `subject`, `role`, `left_at`, `session.outcome`, `external_id`.

## 8. Decision 5: the fork

### 8.1 Why ids matter on a fork, and what a key pointer does and does not fix

The owner asked why ids matter on a fork and whether a self-describing envelope solves it. Two separate things must be true for a fork to copy a ciphertext untouched, and only one is about keys.

**The key.** A fork stays in its origin's app and partition, so it uses the origin's scope. With a sealed value that names its key (§3.1) and a class-and-scope seal (§5), a reader finds the key from the value alone, and the fork copies the ciphertext verbatim. This part is solved, and it is the reason §5 rejects the session id as associated data.

**The ids inside the plaintext.** A fork mints **new** actor and binding ids (`ForkCmd.AgentIDs`, `BindingIDs`: origin id to fork id), and the origin's ids appear **inside the content**: an actor's state (the children it spawned, whom it waits for), a message's addressing (`to`, `from`, who sent it), a spawn's child, a supervisor's report, a held call's correlation, the projection's held and children lists, step notes (`arbor.bound`'s binding ids, `arbor.activity`), the step entries and outbox payloads the model and the tools wrote (a tool result that names a child), and the state documents in the ArtifactStore. Today `_fork_rekey*` rewrites every old agent or binding id token in those texts, eagerly at fork time for copied rows and on every read for the blobs a fork shares (`turn_step_read`, `outbox_read`). A key pointer fixes nothing here: it is a rewrite of **plaintext**, and a value that is copied unchanged says the origin's ids while the fork's actors have other ids. A sealed value cannot be rewritten by SQL, so the rewrite has to move.

### 8.2 The options

- **(a) Rekey in Go at fork time**: decrypt each copied value, rewrite with `domain.RekeyJSON`, re-seal, write. A fork becomes O(session size) in crypto and loses "a fork copies rows, not bytes" and the shared blobs. Quality replays fork once per case and per arm, so this is the cost that matters.
- **(b) Content refers to actors by a session-relative handle, so a fork rewrites nothing.** There are two ways to build it, and neither is cheap.
  - *(b1) Handles at the boundary.* The node translates ids to handles when it seals and handles to ids when it opens (a handle is the actor's spawn ordinal in the session, which a fork copies unchanged, so the same handle resolves to the fork's id). Nothing needs to change in `domain.Step`: the mapping is precomputed per agent row (a `handle` set when the actor is spawned, copied by fork; there is none today: `agent.path` is built from ids, `/{root}/…/{self}`, and `name` is not unique among children). But the translation is a **scan of every plaintext for id tokens at every seal and every open of every session**, forked or not, the same token scan `_fork_rekey` does today, now on every write and every read instead of only on a fork's copies. It must find an id wherever the model, a tool or the app put it (inside a string the model wrote, in a tool's JSON), and an id it misses stays an origin id in the fork: the same coverage as the rewrite, at a much higher price, and a new class of silent staleness in sessions that were never forked. It also changes what the model sees in its own transcript unless the translation is undone at read, which it is, so the work is paid twice.
  - *(b2) Session-local ids in the kernel.* An actor's id unique only within its session, so a fork keeps the ids and nothing needs rewriting anywhere. `agent.id` is a global primary key used by the claims, leases, notices, the placement prefix and routing (`store/routed` routes by an id's prefix) and every procedure. This is a rewrite of the kernel's identity model, the opposite of this brief.
- **(c) Rekey at read time in Go after decrypt.** `domain.ForkRekey.Applies(pos)` is the rule the views already apply to blobs: a row at or before the fork point is read with the origin's ids rewritten. It extends to every value that has a position (step entries, outbox payloads, messages by `seq`, events), done by the decorator after decrypt, **once** (a rekey is not idempotent: a new id that holds an old one as a token would be rewritten twice, so the clear head members are rewritten eagerly by SQL as today and the sealed rest by the decorator, never both by one party).

### 8.3 Decided (owner, D3): (a), rewrite in Go at fork time, for everything; not (b), not (c)

(b1) pays the scan on every session to save it on forks, which are rare; (b2) is a different kernel. (c), rekey at read, which the first draft recommended for positioned rows, is dropped by the owner's ruling: it keeps a rewrite on every read for the life of a fork and a second party that rewrites ids. The mapping the rewrite wants already exists on the fork's own rows (`session.fork_ids` and `ComposeForkIDs`), so (a) needs no new data and no change to `domain.Step`.

The decorator's `ForkSession` reads the origin's rows that can carry ids (state, projection, and the positioned entries, outbox payloads, messages and events up to the fork point), decrypts each, rewrites it with `domain.RekeyJSON` through `ForkRekey` and `ComposeForkIDs`, re-seals it under the same scope with a new nonce, computes its new keyed digest, and hands the rewritten values to the store in the `ForkCmd` (`States`, a new `Projections`, and a set of rewritten blobs keyed by the origin's digest). The store copies those instead of running `_fork_rekey*` over sealed text. A value whose rewrite changes nothing keeps its digest and is shared, not copied, so the sealed rows that hold no origin id (most of a transcript's text) stay shared by reference. Every value is rewritten once, at the fork, so a rekey is never applied twice, and the views `turn_step_read` and `outbox_read` no longer rewrite on read; the clear head members are rewritten eagerly by the store as today and the sealed rest by the decorator, never both by one party. Forks of forks compose through `ComposeForkIDs` as today.

SQL's views and `_fork_rekey*` over a sealed body are a no-op by construction (a sealed text holds no token that equals an id: the base64url body is one unbroken run, and the prefix, the algorithm and the key id are separated by `.` and `#`, which no id token spans; the key id is the scope, which names an app and partition, never an actor); a test asserts it (`TestRekeyLeavesASealedValueAlone`) so a change of the sealed form cannot break it silently.

Cost on the hot paths. A fork is O(session size) in crypto: a decrypt, a rewrite, a seal and an HMAC per rewritten value, about 2 µs for a 4 KiB value by §10's measurements, and "a fork copies rows, not bytes" holds only for the values the rewrite leaves alone. The owner accepts it (D3): a fork may take seconds, and if it is ever needed it may be made asynchronous (the fork's session is not opened until its rewrite is done); nothing of that is built now. Quality replays fork once per case and per arm, so C4 measures a quality run before and after. A read of a forked session costs nothing extra. This changes `fork_session` in `002_procs.sql` (it takes the rewritten values instead of rewriting), so C4 carries the plan survey's whole grid like C3. Tests that cover it, all of which must pass wrapped (Decision 6): `domain/fork_*_test.go`, `domain/coordtest/fork.go`, `forkrekey.go`, `forkstatenote.go`, `forkat.go`, `forkpoints.go`, `forkplan.go`, the model in `domain/coordtest/stress/model.go` (its `ForkSession`), and the `fork_session` plan survey. The stress model compares what the store returns, which is plaintext through the decorator, so it needs no change, only a run through the wrapped store.

## 9. Decision 6: where the codec sits

**Recommended (ruling 6).** A decorator at each seam, in the shape of `store/routed`: `content/kernel` (the kernel's eight interfaces), `module/<name>/sealed` for the memory, artifacts, quality, coding, outbound and schedules module stores, `content/ephemeral`, `content/artifact` and the archive writer (which needs none of its own: it reads through the decorated ledger and writes through the decorated ArtifactStore, so the file is sealed as one artifact; an import reads plaintext rows from it and the decorator seals them under the **new** session's scope, cost O(session), already the cost of an import). The package `content` imports `domain` only; a module's `sealed` imports `domain`, `module` and its own module; the root wires every decorator and is the one place that names a concrete store. The decorators are stateless and hold no key.

- **The honesty test** (`internal/boundaries`, `TestEveryStoreMethodIsClassedForContent`), beside `kernelClasses`: every method of the kernel's interfaces, every module store, the ephemeral store and the artifact store is classed `in` (content crosses into the store), `out`, `both` or `ctl` (control only), and the test fails on a method it does not name. Appendix C is the kernel's table.
- **Field tags** keep the classes from drifting from the structs: every field of a row struct that crosses a seam carries `content:"seal|head|clear"` (the way `arbor` tags classify settings; `TestTheConfigurationWalks` is the model), and `TestEveryRowFieldIsClassed` walks the structs and fails an untagged field. The decorator's per-method code is hand-written (reflection on the commit path is not worth its cost); a test compares each method's field list to the tags.
- **The contract suites run against the wrapped stores** on every implementation: `coordtest`, every module's `storetest`, `ephemeraltest`, `artifacttest`, each with the codec over memory, SQLite and Postgres. **The memory store is wrapped too**: the suite must prove the codec on the store that models failures, and a behaviour difference between the plain and the wrapped store is a bug in the codec. The suites' fault scenarios run wrapped, with the cipher itself failing (Decision 10).
- **A sealed store is sealed from the first byte or never**: a plain value read in sealed mode fails closed (`internal.content_unsealed`, naming the class), never returned as content.

## 10. Decision 7: cost, the hot path and the per-token deltas

**Measured** on this machine (Apple M5 Pro, arm64, Go 1.27, hardware AES; a throwaway benchmark outside the repo that builds the AES block and GCM per call as `EnvelopeCipher` does): AES-256-GCM seal of 64 bytes 315 ns, 4 KiB 1.1 µs (3.8 GB/s), 64 KiB 12 µs (5.5 GB/s), 1 MiB 200 µs (5.2 GB/s); HMAC-SHA-256 of 4 KiB 1.5 µs (2.8 GB/s). amd64 with AES-NI and PCLMULQDQ is the same order (several GB/s per core); it is **not measured here** and C1 measures it on the CI runners (arm64 and amd64) before the numbers are relied on. The keyed digest is one HMAC pass over the plaintext, measured above; C1 measures amd64.

Per commit: three to six seals (entries, state, projection (sealed once, the same text stored on the agent and the step), send bodies, notes), the entries the biggest at 20 to 200 KiB: 4 to 40 µs of GCM, plus a few tens of µs of HMAC for the digests of the blobs. A model call is seconds; this is below the noise of the commit's round trip. Per turn start: decrypting the journal since the last compaction, at most about a megabyte: under a millisecond. A claim decrypts the pending messages and the resume steps. Key lookups are cached and ready as AEADs, so no key work lands in a transaction.

**Stream deltas are sealed.** They are the model's output before it is committed, they sit in Redis (capped by `DeltaMaxLen`, expiring by `StreamTTL`), and a Redis dump is as bad as a database dump. The cost is one 64-byte seal, about 0.3 µs, with the scope already in the turn's hands (no lookup), against a Redis append of tens of microseconds. The `text` and `payload` fields are sealed, the names and the control fields (`kind`, `epoch`, `for`, `at`, `prev`, `trace`) are not, because the tail, the sweeper and `StreamPrev` read them. The envelope's overhead per fragment of a few bytes is a memory cost bounded by the cap (§3.1).

What is not free: reading a payload with a head parses it (kinds with no head are not parsed); a read of a forked session rewrites ids per row (Decision 5); a quality monitor and a gather decrypt every entry they match, which they already read; the wrapped contract suites run the Postgres suites twice, so the integration job grows, and a PR runs only what its change reaches (`scripts/affected`).

## 11. Decision 8: search, indexes, derived content, and blobs

**Search (ruling 9).** The artifacts module's BM25 index is built in process from decrypted bytes (`module/artifacts/search.go`, at most 256 entries) and never persisted, so it keeps working with no change, and **plaintext sits in the node's memory** while it is cached; the cache's size and signature rule bound it, and `content.search_index_ttl` (a new env-scope key, default five minutes) drops idle entries so plaintext does not stay as long as the node. The memory module has no persisted index: its window's index is one line per note built per window from `note_key` and the description, both read through the decorator after decrypt, at the cost of decrypting every visible note's description per window (small: a description is a line). The session listing's text search covers `id`, `external_id` and label values, which stay clear, and no sealed content, so a console search finds sessions by label and not by message text; message search is a feature the search brief may add, never by reading sealed columns in SQL.

**Embeddings** (`docs/2026-12-26-design-embeddings.md`; owner, D7). The index holds **redacted text**: the PII detector (§14A) replaces values with typed markers before text is embedded or indexed for BM25. An index built from text a detector ran over is **stored clear** (so it can be searched in SQL, and pgvector and an external backend become usable), because it holds markers where identifiers were. An index with no detector run is **sealed** like what it came from, under the scope of the thing it embeds, with a clear id, and searched in memory from decrypted vectors per scope, as the artifacts search is, with the same plaintext-in-RAM statement. "A detector ran" means a detector other than the built-in default, which flags nothing, so a node with no detector seals. The node's status reports the mode. The limit, stated plainly: a detector catches identifiers, not sensitive facts, so a redacted index can still carry a fact no detector names; an app whose sensitive part is the facts keeps the sealed mode. Embeddings leak much of their source text, so an index is never stored clear unredacted.

**Blobs and chunked sealing** (attachments brief §10, input 3). An ArtifactStore blob (an upload, a screenshot, a document, an exchange record, a quality prefix) is sealed by a **STREAM-style chunked AEAD**, the construction of Hoang, Reyhanitabar, Rogaway and Vizár (2015) built over the standard library's AES-GCM with HKDF from `golang.org/x/crypto` (no Tink, owner D2): a header with a random salt and nonce prefix and the self-describing key id of §3.1 (algorithm `c`); a per-blob key derived by HKDF from the scope's key and the salt; fixed segments of 1 MiB, each sealed with a nonce made of the prefix, the segment index and a final-segment flag, and the blob's class and ref as associated data. Properties: a range read decrypts only the segments it spans (the blob is stored as segments, so S3 range reads and a streamed download work, the plaintext offset computed from the segment index); a truncated or reordered blob is detected (the final flag and the index are in the nonce); a segment cannot be moved to another blob (the salt and ref are in the key and the data). A small blob is one segment; one format for all sizes. It is written once, in `content/artifact`, with the construction's published test vectors and the truncation, reorder and cross-blob tests of C5. 1 MiB segments make a 15 MiB attachment fifteen seals (about 3 ms) and a range read one.

Because a blob is named by its keyed digest (Decision 3), sealing it needs no deterministic mode: a second `Put` of the same plaintext in the same scope computes the same ref first, finds the object, and stores nothing. `Copy` from one home to another stays inside the store (no bytes through the node) when both homes are in **the same scope**, which is a fork's case and the quality case-keeping case (the blob's associated data is the scope, class and ref, none of which names the home); a copy across scopes is read, opened, sealed and written, and the contract says so (attachments brief input 2).

**Erasing a participant, and the blobs they uploaded** (attachments brief wave A7 deletes them by uploader). **Decided (owner, 2026-12-26, D6).** By default an upload is sealed under the partition's key, like all session content: the session's agents and forks read it with no further key, a participant erase deletes the objects by `CreatedBy` (A7: a delete by ref, which works on sealed blobs), and a backup of the bucket from before the erase stays readable until the partition's key is destroyed, which the erase documentation says. A per-app setting, `uploads.seal_under` (`partition`, the default, or `participant`; an app-scope key with its `arbor` tag and its words in `catalog/settings_schema_text.go`, read when the upload is sealed), seals an upload under the uploader's own scope `app/<app>/participant/<subject>` instead.

*Erase by key.* The participant's erase destroys that key, so the file is unreadable everywhere it was copied, backups of the bucket included. *The "file removed" read.* After that a read of the upload answers `not_found.cipher_key`, which the attachments brief's read maps to a typed *file removed* result: the transcript keeps its reference, and the agent is told the file is gone, rather than a call failing. A replay or a fork of the session reads the same. *What survives.* Text derived from the file (a conversion, an extraction, a description the model wrote, an index entry) is not the file: it is sealed under the partition's key like all session content, and stays readable until the partition's key is destroyed. The setting protects the original bytes; an app that must remove what the file said removes the derived text by its own erase. *The price.* The uploader's key must exist for as long as anyone reads the file (a fork, a replay, a later turn); `Copy` across a fork needs the participant's key; §3.1's scope check allows a participant scope under the session's app; and the file's keyed digest is under the participant's MAC subkey, so dedupe is per uploader.

## 12. Decision 9: key lifecycle

- **Rotation.** `EnvelopeCipher.Rotate` makes the scope's next version and keeps the old ones: new writes seal under the new version, old values open by the version in their key id. Re-encrypting old values is optional and is the command `arbor admin recrypt --scope` (wave C10): it walks a partition's rows with the decorator and rewrites each under the current version, bounded by a budget and resumed by a cursor like the consistency checker. Until then an old version stays in the secret plane; destroying a version before it is recrypted makes its values unreadable, so the command refuses to retire a version still named by a row it can find (the checker reports versions in use). Root rotation (`--master-key-ref`) rewraps keys, never content.
- **Destruction is erase.** A partition erase (`ScopeEraser`), a participant erase and a purge destroy keys as they do now; with content sealed, that makes every copy unreadable: the database, a backup, the archive files, the blobs, Redis. A purge of one session does not destroy its partition's key (other sessions use it): it deletes the rows and the blobs the garbage rule frees and its archive file, and what a backup holds of it stays readable until the partition's key goes. That is the exact statement the erase documentation makes; per-session shredding is not offered.
- **Backups and archives.** The archive file is sealed under the session's scope as one artifact; a destroyed key makes old archives unreadable, which is the point, and the retention story is "keep the key as long as you keep the archive". An import re-seals into the importing session's scope (the origin's partition for an import with an origin).
- **Availability.** A key service that is down makes sealing and opening fail `unavailable.cipher_key` (retryable), a commit fails retryable and the step is retried by the runtime as any store outage; reads under already unwrapped keys continue for the key TTL, and `content.key_stale_ok` (default off) lets a node keep serving reads with a key past its TTL while the key service is down.

## 13. Decision 10: the seam is pluggable (the owner's requirement, 2026-12-26)

**Requirement.** The codec and the key source are interfaces an embedder replaces through a `With…` option on the composition root, as `WithAuthenticator` does: a cloud KMS (AWS KMS, GCP KMS, Vault Transit) wrapping data keys instead of the built-in root key, or a different cipher entirely. The decorators, the policy tables, the honesty test and the classes stay Arbor's; only encryption and keys plug.

**Is `domain.Cipher` the seam? No, not alone.** `Cipher` (`Encrypt`/`Decrypt` by scope and id, an `Envelope` out) is right for the secret plane and stays, as `WithCipher`. It cannot be the content seam because content needs two things it does not have: a **keyed digest** (Decision 3: refs and state hashes) and **streaming** (Decision 8), and because a per-call remote `Encrypt` is too slow for the hot path (a KMS round trip is milliseconds; a delta is microseconds). So two new interfaces in `domain`, at two levels, both optional to replace:

1. **`domain.KeySource`**, the common plug (a KMS, Vault, an HSM): it hands out **data keys** and Arbor does the AES locally.

   ```go
   type KeySource interface {
       // DataKey returns the scope's key at a version (0 = current): 32 bytes,
       // its id "<scope>#v<n>", valid until Expires (a cache's bound).
       DataKey(ctx context.Context, scope ScopeKey, version int) (DataKey, error)
       // Subkey derives a purpose's key from the scope's (HKDF), so the
       // digest and the stream keys differ from the seal's.
       Subkey(ctx context.Context, scope ScopeKey, version int, purpose string) ([]byte, error)
       Rotate(ctx context.Context, scope ScopeKey) (version int, err error)
       Destroyer // Destroy(ctx, scope): erase is key destruction
   }
   ```

   A KMS adapter implements it by `GenerateDataKey` / `Decrypt` of a wrapped key kept in the secret plane's record (the plane keeps the wrapped bytes, the KMS the wrapping key) and a bounded cache. The built-in implementation is `secrets.EnvelopeCipher` (it already has `currentKey`, `unwrap`, `Rotate` and `Destroy`; it gains `Subkey`), so the default node needs no new code path. Option: `arbor.WithContentKeySource(domain.KeySource)`.

2. **`domain.ContentCipher`**, the whole replacement (a different cipher, a library that never exposes keys, a remote service that accepts its latency): `Seal(ctx, scope, class, plaintext) (string, error)`, `Open(ctx, scope, class, sealed) ([]byte, error)`, `Digest(ctx, scope, data) (string, error)`, `SealStream` and `OpenAt` for blobs, and `Destroyer`. The built-in `content/cipher` implements it **over a `KeySource`** with AES-256-GCM, HMAC-SHA-256 and the chunked stream, which is why plugging a key source is enough for a KMS; the default is `cipher.New(EnvelopeCipher)`. Option: `arbor.WithContentCipher(domain.ContentCipher)`, which, when given, replaces the built-in cipher and ignores a key source. The sealed text's algorithm field (§3.1) names the family, so a node refuses values from a cipher it was not given.

The secret plane keeps `WithCipher`; an embedder with one KMS passes it to both options (one adapter implementing `KeySource` and `Cipher`; a `secrets.CipherOver(KeySource)` helper is part of C1 so a KMS author writes only the key source).

**The contract suite** every implementation passes, in the shape of `auth/authtest` and `coordtest`: `domain/ciphertest` with `Run(t, open func(t) Harness)`, a `Harness{Source|Cipher, Rotate, Destroy, Clock, Faults}` and named groups, each a test that fails alone and says what to fix:
- seal and open round-trip every class, empty, large and binary; the same plaintext always seals differently (random nonce);
- the class, the scope and the version are bound: opening under another class or scope, or after a tampered byte, fails, and a value sealed under one scope never opens under another's key; the sealed value names its key, so a reader opens it with nothing else;
- the keyed digest is stable per scope, differs across scopes, and is not a plain hash of the plaintext;
- stream: a range read returns the bytes of its range; a truncated stream, a reordered segment and a segment of another blob are each refused;
- rotation: a value sealed before opens after it; new seals use the new version;
- destroy: a destroyed scope's values never open again (`not_found.cipher_key`), its parents' and siblings' still do, and a later seal makes a new key;
- failure: a key service that fails, times out or is down answers `unavailable.cipher_key` (retryable, never `internal`), and a done context is refused as `unavailable`, as every store does (CLAUDE.md "Contract tests");
- caching: n seals call the key service at most a constant number of times (the harness counts calls), so a KMS adapter that calls per seal fails the suite and its author learns it before production;
- concurrency under `-race`, and a key expiring mid-call.
It runs against the built-in cipher over the memory, SQLite and Postgres secret stores, and against `ciphertest.Fake`, an in-memory key source with call counters and faults (a stand-in KMS, the way `fakeissuer` stands in for an issuer), which proves the seam admits a second implementation. The decorators' own contract runs (Decision 6) take the cipher as a parameter, so a plugin's author can also run `coordtest` wrapped with their cipher.

**Search and embeddings are the same pattern, in their own briefs**: a pluggable search backend is an interface in `domain` over decrypted text with its own `…test` suite; this brief only fixes that a backend which stores anything outside the node owns its protection (Decision 8).

## 14. Decision 11: configuration, the first boot, and what stays outside the codec

**Recommended (ruling 11).** Encryption is **on whenever a master key or a key source is configured, off with a warning otherwise, and a `--dev` node may run clear**. Flag `--content-encryption auto|on|off`, default `auto`: `on` with no key is refused at boot (`unavailable.cipher_key` naming the flag); `off` without `--dev` is refused unless `--allow-clear-content` is also given, which logs an error line every hour and shows on the console's Overview (a node that stores in clear should be seen to). Env-scope settings, each with its `arbor` tag and words in `catalog/settings_schema_text.go`: `content.key_ttl`, `content.segment_kib` (blob segment, default 1024), `content.search_index_ttl`, `content.key_stale_ok`. No app scope: whether content is sealed is the environment's.

**The first boot, and the no-backwards-compatibility rule.** A node records the mode once, as a node-owned record at the environment scope (`content-mode`: `plain` or `sealed`, put if absent through `Plane.NodePutIf`, one winner; `domain.NodeSecretNames` gains it). A node of the other mode refuses to open the database, `conflict.content_mode`, naming the database to delete: the schema check's rule (`schema_check.go`: delete, never migrate); the schemas do change (D4's scope columns and the digests), so the schema check refuses an old database already, and the `content-mode` record catches the same schema opened in the other mode. A plain value read in sealed mode fails closed (Decision 6). No code reads an old clear row into use; no conversion command exists for a clear database (§18). This does not end CLAUDE.md's "No backwards compatibility": the first production release's migration path stays its own work, and a sealed database is a thing that path must carry (a migration reads and writes through the decorator).

**Outside the codec (ruling 8).**
- *Outbound targets.* `outbound_cursor.target` holds a webhook URL and header literals (`module/outbound/module.go:568`: a run-time A2A push config's values are literals). They are credentials, not content: the module writes the literal values into the secret plane at the session's scope under names **it minted** and keeps the references in the row, and resolves only those, never a name a caller supplied (the comment's rule against resolving a caller's text as a secret reference stands). A partition erase removes them with the scope.
- *The webhook* sends plaintext: it reads the entry from the ephemeral stream through the decorator and so receives opened text; the module sits above the ephemeral codec, and leaving the node is the app's declared choice.
- *Telemetry.* The default `metadata` mode carries no content (checked: `telemetry/genai.go`; the fleet's trace store drops content unless `--trace-store-content`, while the node's memory store and the OTLP exporter keep it either way). `--exchanges-otel=content` is an **explicit opt-out of content protection** and the node says so: on a sealed node it is refused at boot unless `--exchanges-otel-content-unprotected` is given, which logs a warning at every boot naming the exporter; the fleet's shared store keeps refusing content. Error texts that copy a provider's or a tool's reason into a log line (`domain.Error.Reason`, `loop/exchange.go:406`) are a leak a test greps for with planted content in every sealed class.
- *Directory.* `directory_identity.name` and `attributes` are personal data: sealed under the environment's scope (class `directory.pii`, wave C9); `subject`, `audience` and the invite's `code_hash` stay clear (they are the sign-in's keys and are in tokens and logs by design). The directory is not placed and has no partition, so it has no finer key; `attributes` are matched by roles in Go after the read.
- *The catalog* (builds, releases, revisions, labels, prompts, ingresses, tunables, spend) stays clear: the author's code and prompts, not tenant content (§1).

## 14A. Decision 12: the PII detector seam (owner, D5, 2026-12-26)

**Decided.** Control fields stay clear by rule: `external_id`, labels, instance keys and memory note keys (a key may refer to personal data but does not hold it; bodies are sealed). On top of the rule the owner asked for a **pluggable PII detector**: an interface an embedder replaces, that classifies a value at write and decides whether it may sit clear.

```go
// domain
type PIIDetector interface {
    // Detect classifies one value at write. Where names the field's class
    // ("kernel.external_id", "memory.note_key", "search.index", ...).
    Detect(ctx context.Context, scope ScopeKey, where string, value string) (PIIFinding, error)
}

type PIIFinding struct {
    Flagged  bool      // the value holds personal data: seal it
    Terms    []string  // safe terms a flagged value may be matched on (a domain, a last four,
                       // a bucketed age); never the personal data itself
    Redacted string    // the value with each span replaced by a typed marker ([EMAIL], [PHONE]);
                       // equal to value when nothing was found
    Spans    []PIISpan // the kind and offsets of what was found
}
```

The option is `arbor.WithPIIDetector(domain.PIIDetector)`. The built-in default, `domain.NoPII`, flags nothing: a node with no detector behaves as §1 says and pays nothing. The in-memory implementation, `piitest.Memory` (a table of patterns, with the failure modes: the detector down answers `unavailable.pii_detector`, a done context is refused as `unavailable`), stands in for a real one the way `ciphertest.Fake` stands in for a KMS. The contract suite is `domain/piitest.Run(t, open func(t) Harness)`, in the shape of `ciphertest`, and runs against the memory implementation and any embedder's: a flagged value has a finding whose `Terms` hold none of the flagged text; an unflagged value comes back unchanged; redacting `Redacted` again finds nothing; a failing or unavailable detector fails the write, never writes the value clear.

What a finding does. A flagged value is **sealed** (class from `where`) and **looked up by its keyed digest** (§6: equality only, stored beside the envelope); its `Terms`, if any, are stored clear beside it for matching, and nothing else is. An unflagged value stays clear, as the rule says. A flagged label therefore cannot be matched by `@>` on its text, only by the digest of the whole value or by `Terms`; the stores keep a `digest` column beside each field the policy table marks `detect` (fresh schema, no migration). The users are the kernel's `external_id`, labels and instance keys, the memory module's note keys, and search indexing: the embeddings brief indexes `Finding.Redacted` and defines nothing of its own. The detector runs only on the fields the policy table marks `detect`, never on bodies (they are sealed already). A detector that is down fails the write retryably, so a value is never written clear because the detector was away.

Limits, plainly. A detector catches identifiers (a name, an email, a number), not sensitive facts ("she is pregnant"); sealing is what protects facts, and the detector only decides what may sit clear for search. The default flags nothing, so by default every control field stays clear and the documentation still tells authors to keep personal data out of them. Wave C11.

## 15. Build waves

Every wave lands on `main` by pull request (not `store-fixes`: nothing here is a defect of the kernel). A schema is created fresh (D4's scope columns and the digests change the CREATEs of the kernel's three stores and the modules'), and **C3 and C4 change statements in `002_procs.sql`** (`_blob_put`, `commit_step`, `import_session`, `fork_session`), so the plan survey's pins move and the whole grid (`scripts/plan-survey.sh 40m grid`) runs before each of those two pull requests, with a dispatched integration run on any wave that touches a store. Tests are written red first. Sizes: S under two days of a builder, M a week, L two. `CLAUDE.md`'s layout and import rules are edited in the wave that adds the package.

**C1 (M). The seam, the primitives and the suite.** `domain.KeySource`, `domain.ContentCipher`, `domain.Digester`, `domain.ContentScope`, the sealed text's form and parser; `EnvelopeCipher` gains `Subkey` and a ready-AEAD cache; `content/cipher` (AES-256-GCM random, the keyed digest, the chunked stream; no AES-SIV, no Tink); `domain/ciphertest` (the suite and `Fake`); the options `WithContentKeySource` and `WithContentCipher`; `secrets.CipherOver`; the amd64 measurement recorded in the PR. *Red first:* the suite against the built-in cipher and `Fake`. *Stores:* none. *Boundaries:* `content/cipher` imports `domain` and `golang.org/x/crypto`, imported only there (`TestContentCryptoStaysApart`, like `TestJOSEStaysApart`).

**C2 (M). The classification and the skeleton decorators.** The `content` field tags (`seal`, `head`, `clear`, `detect`), `TestEveryRowFieldIsClassed`, `TestEveryStoreMethodIsClassedForContent`, the payload policy tables (`domain.PayloadPolicy`, per record and kind, Appendix A.2 and A.3), `SessionID` and the scope pair on `StepCommit`, `TurnStep` and every content write path (D4: the stores set and check them against the session row, refuse a mismatch `conflict.content_scope`, and carry the scope as columns on the content rows; every store's contract test), `content/kernel` as a pass-through (identity codec) wired in the root, the wrapped contract suites running on the memory store. *Red first:* the two honesty tests, the policy table's test (every member a procedure reads, from Appendix B, appears in a policy) and the scope-mismatch refusal on all three stores. *Stores:* the three kernel stores.

**C3 (L). The kernel's content.** Seal and open state, projection (the split with `held_n`, both SQL listings), params, payloads (messages, outbox, events, entries, notes), participants' names, outcome's successor, lifecycle `successor` and `export`; blobs sealed at random with their keyed digest taken from Go (`_blob_put`, `commit_step` and `import_session` take it; D2); `content-mode` and the boot check. *Red first:* the wrapped `coordtest` on memory and SQLite, then the Postgres integration run and the stress harness on the wrapped store, a test that no sealed column's plaintext appears in a dump of the database (planted strings), and `TestRekeyLeavesASealedValueAlone`. *Stores:* kernel, three implementations; `sessionlist.go` in both SQL stores; `002_procs.sql` changes (the three procedures above), so the plan survey's pins move and the whole grid runs before this wave's pull request.

**C4 (L). Fork, import and the archive.** The rewrite of Decision 5 (D3): `ForkSession` in the decorator decrypts, rekeys, re-seals and digests every value that can carry an id and hands the store the rewritten values (`ForkCmd.States`, the new `ForkCmd.Projections` and a rewritten-blob set); `fork_session` takes them instead of rewriting, and the read-time rewrite of the views goes; import re-seals under the new scope with new digests; the archive is written and read through the decorators (archive format version bumps); the garbage rule is checked with shared and rewritten blobs; a quality run is measured before and after. *Red first:* every fork test of `coordtest` and `domain`, the stress model's fork runs and a fork-of-a-fork read, wrapped, on the three stores. *Stores:* kernel, and `002_procs.sql`: the plan survey's whole grid before the pull request.

**C5 (M). The ArtifactStore.** `content/artifact`: blobs sealed by the chunked stream with class and ref as data, range reads, `Copy` rules (same scope inside the store, else read-seal-write), `Stat`/`List`/`SetDescription` (the description sealed in place; mime and creator clear), the `uploads.seal_under` setting (D6) with the participant scope and the "file removed" read, the archive file and exchange records through it, `artifacttest` wrapped on localfs and S3's fake. *Red first:* the stream's vectors (truncation, reorder, cross-blob) and `artifacttest` wrapped.

*Built (2026-12-26), where it differs from the paragraph above.* The package is `content/artifact` (`Seal(inner, cipher, scopes)`), and the chunked stream itself is C1's (`content/cipher`), not rewritten here. The inner store cannot name a blob by its plaintext's ref (it hashes what it is handed), so `ArtifactStore` gains `PutNamed(ctx, Artifact, data)` (a caller-named ref and record, `Bytes` the plaintext's length) and `GetRange(ctx, home, ref, off, n)` (an `ArtifactRange{Artifact, Data, Total}`; the memory, local and S3 stores implement them, S3 with a Range request), and `domain.ArtifactSealer` (`PutUnder(scope, …)`) is what a sealing store adds for an upload. Homes are placed by `HomeScopes`: a session id on its row's `ContentScope`; `artifacts~<app>~p~<partition>` on the partition; `artifacts~<app>~app`, `quality~<app>~prefixes` and `coding~<app>~outputs` on the app (those homes name an app only, and a quality prefix is copied between cases of any partition); `catalog~<app>~packages` (code) is stored clear; any other `~` name is `internal.content_home`. A participant-sealed upload is found without a record field: the stream's header names its scope, a read tries the home's scope and then the creator's participant scope in the home's app. The ref stays `ArtifactRef` (SHA-256 of the plaintext), so the keyed digest (C6) is untouched; until C6, one plaintext in one home has one seal (the same bytes put under another key are `conflict.content_scope`). Sealed blobs cannot be put under a session home before the session row exists (the placement reads the row): `ImportSession` puts the archive's state documents first, which C4 must reorder or state the scope for (built in C4: `PutIn` and `CopyIn`, below).

*Built (2026-12-27), where it differs from the C4 paragraph.* The decorator plans the fork over the origin's opened rows with the same `domain.PlanFork` the stores run and hands down `ForkCmd.Rewrites` (`domain.ForkRewrites`: the sealed values of the rows the rename changed, by the origin's actor id, message seq or position), not the `ForkCmd.Projections` and a rewritten-blob set the paragraph names. A store given rewrites renames only what it can read (a clear head), writes the sealed values it is handed (`plan.OwnBlob` on memory and SQLite; `fork_session`'s `p_rewrites` on Postgres, with `_with_enc` and `_merge_rewrite`) and keeps no rekey-on-read for that fork; a plain node keeps the read-time rename of the views, so "the read-time rewrite of the views goes" is not done: removing it would change the plain fork for no sealed gain. The archive needs no format change: its rows are read opened by the decorator and the file sealed by C5's store, an import reseals under the new scope, so the version does not bump. The blob hazard is closed by `ArtifactSealer.PutIn` and `CopyIn` (the caller states the scope of a home whose row is not written; the row decides when it exists), used by `WriteForkBlobsIn` and the import's state documents. The C3 refusal (`unavailable.content_fork`) and its skip list are gone: the 19 scenarios run sealed on all three stores.

**C6 (M). Keyed digests.** `domain.Digester` through the runtime, `usecase` (fork, import, session step, state docs), the quality checks and `domain/check.go`; `ArtifactRef` and `StateHash` keyed on a sealed node and SHA-256 on a plain one; the note field renamed `sha256` to `digest`, with a console handoff note (`docs/console-handoff/<date>-state-digest.md`), the archive and golden files, the CLI and client. *Red first:* two scopes hold different refs for one document, and a fork and a compare still agree.

**C7 (M). The modules.** `module/<name>/sealed` for memory (description, body, call result sealed; `note_key` and the keyed `digest` clear; the no-op check by the keyed digest column), artifacts (patch; the kind's `name` stays clear), quality (every `doc`, the per-column error and reason texts, the prefix blobs through C5), coding (`approval.key` replaced by its keyed digest, `wait.pattern`, the error texts), outbound (target to the secret plane, error texts), schedules (error texts); each module's `storetest` wrapped; the artifacts search statement and `search_index_ttl`. *Red first:* each module's storetest wrapped on the three stores.

*Built (2026-12-28), where it differs from the paragraph above.* A package `module/<name>/sealed` per module (memory, artifacts, quality, coding, outbound, schedules; connections holds no content, the module's class table says so) with `Wrap(store, domain.ModuleSealer)`: `ModuleSealer` (domain/modulecontent.go) is the cipher plus a `SessionReader`, and derives a row's scope (`RowScope`: the session row's `ContentScope` read at each call, else the partition, else the app); a plain value read is `internal.content_unsealed`, a value of another scope `internal.content_scope`. The root builds it before the modules, which now take the sealed kernel and blob stores (before C7 they were built on the unwrapped ones, so a module's blobs and ledger reads skipped the codec) and make their own stores on `storeBase(coord)`. D4 for a module is the decorator deriving the scope from the row and the session row, never from the caller: no scope is stated, so none can mismatch. Each module's `TestContractSealed` runs its storetest through the codec on the three stores. **D16:** `quality.Home(app, partition)` and `coding.Home(app, partition)` (`quality~<app>~p~<partition>~prefixes`, `coding~<app>~p~<partition>~outputs`; with no partition the old app home), placed on the partition by `HomeScopes`; quality's prefix reads find the origin partition from the cases holding the file (`PrefixIn` when the caller has the case); `TestAPartitionEraseLeavesItsPrefixAndOutputBlobsUnreadable` shows an erase leaves the blobs unreadable by the key's destruction alone.

Where the code departs from the paragraph above (each also in the pull request): **memory** seals `description` and `body` and keeps no `digest` column: the no-op check is the decorator's (it reads the stored note, opens it and, when the write says the same, passes the stored sealed text, which the store finds equal), at the price of a read per write and an extra version when a writer races between the read and the write; the call's `result` is `{key, scope, version, flags}`, all control by D5, so it stays clear, but the call's request digest (an unkeyed hash of the note's text, in a clear column) is sealed, since the store hands the first call's digest back and a keyed digest cannot be turned back. **Artifacts** seals the version's `patch`; `search_index_ttl` is C9's setting and is not built. **Quality**'s stores write one JSON `doc` per row from the Go struct, so a row is stored as its clear head plus the whole row sealed in `$enc` (class `quality.doc:<kind>:<id>`) instead of sealing a column; the sealed whole and a replay's app and partition (its scope) ride in the row's own JSON (`quality/hidden.go`: unexported fields, `Enc()`/`WithEnc`, `Placed()`/`PlacedIn`), so the shape the API and the console read is unchanged; a run is sealed under the probe's origin partition, else the app. **Coding** seals `host_reason`, `host_save_cause`, the owed destroy's `cause`, `coding_wait.pattern` (under the session's content scope) and `coding_approval.key` is a keyed digest under it; `coding_call.outcome` holds only `answered`, `refused` or empty and stays clear. The stores' 240-byte cut of a cause skips a text already sealed. **Outbound** seals the cursor's `target` in place under the session's scope instead of moving it to the secret plane (a module may not import `secrets`, and minting names is its own work), and `last_error` and `outbound_attempt.error` under the **app's** scope, since `DeadLetters` groups by app. **Schedules** seals `last_error` and the firing's `error` under the session the firing reached, else the app.

**C8 (S). The ephemeral store.** `content/ephemeral`: stream `payload` and `text`, `ctx.kv` values, the context cache, the pump and the tail and the outbound reader reading opened text; `ephemeraltest` wrapped on memory, miniredis and Valkey. *Red first:* the delta path's test with a planted string, and the sweeper's reads of an all-sessions backlog.

*Built (2026-12-28), where it differs from the paragraph above.* The package is `content/ephemeral` (`Seal(inner, domain.ModuleSealer)`: the same cipher-and-session-reader pair C7's decorators take, so the root hands it the one it built, `app.go`, over the timed store and beneath the chaos decorator). What is content is `domain.IsContentKey`, by the key's name: `outbox:` and `deltas:` streams (fields `payload` and `text`), `kv:` hashes (values) and `context:` values; the session's `events` stream (nothing writes it), the fleet's keys, node events, the series and telemetry are none and are stored as they are (telemetry is C9's rule). A value is sealed under `ContentScope` of its session's row with a class that names its place (`ephemeral.stream.<field>/<session>/<key name>`, `ephemeral.hash/<session>/<key name>/<field>`, `ephemeral.value/…`), so one moved to another field, key or session does not open, and a read checks the scope the row carries (`internal.content_scope`) and fails closed on a plain value (`internal.content_unsealed`). A read opens each entry and asks for each session's row once per call, whatever the number of entries, so the sweeper's and the tail's reads of many sessions' streams cost one row read per session.

The delta path does not read a row per token: `domain.EphemeralSealer` (`SessionScope`, `AppendStreamIn`) is what the sealing store adds, and the runtime's delta sink asks for the scope once a turn and appends through it (a store that is not one is appended to as before). `AppendStreamIn` trusts the scope the caller states, the one the turn's claim read, and does not check the row; a value sealed under a scope the row does not carry is refused when it is read, which is the D4 check at the one place an ephemeral value is used. The pump (the outbox's append, per event) takes the lookup, which is one row read a commit. A context cache that holds a plain or unreadable value on a sealed node is an error from `Get`, which the loop already reads as a miss and rebuilds. The pump, the tail, the outbound reader and the A2A and SSE reads needed no change: the root hands each the sealed store, so they read opened text. The contract suite's probes (`Waiting`, `ReadersWaiting`, `KeyCount`) pass through the codec. `ephemeraltest.Run`, `RunFaults` (and `RunRefusals` on miniredis) run through it on the memory store, miniredis and a real Valkey (single server and cluster). Measured (M5 Pro, memory store, `BenchmarkDeltaAppend`): a fragment is 3.3 µs plain and 4.2 µs sealed with the scope stated (about 0.9 µs for the seal and its 13 allocations); the Redis append it sits in front of is tens of microseconds.

**C9 (S). Telemetry, the directory and the surfaces.** The `--exchanges-otel=content` rule, the leak grep over logs and error reasons, the directory's sealed `name` and `attributes`, `--content-encryption` and the env settings with their schema words, the Overview's clear-node notice, the consistency checker's rule (it verifies by opening and reports a value that does not open as `unreadable`, never as missing, and never parses a sealed body), `docs/model.md` and `docs/configuration-model.md` sections, `CLAUDE.md`'s layout and rules, the erase documentation's statements of Decision 9. *Red first:* the checker with a destroyed scope's session.

**C10 (M, may follow later). Recrypt.** `arbor admin recrypt` (§12), the checker's version report, the retirement refusal. *Red first:* rotate, recrypt, destroy the old version, read.

**C11 (M). The PII detector.** `domain.PIIDetector`, `domain.NoPII`, `WithPIIDetector`, `domain/piitest` (the suite and `Memory`), the policy table's `detect` marks and their `digest` columns in the kernel's and the memory module's stores, the write path that seals a flagged value and keeps its `Terms`, the lookup by keyed digest, the settings' schema words. *Red first:* the suite against `Memory`; a flagged `external_id`, label and note key sealed and found by digest; a down detector failing the write. *Stores:* kernel and memory module, three implementations each.

The order is C1, C2, C3, then C4, C5 and C11 in parallel, C6, C7 and C8 in parallel, C9, C10. C11 follows C2 and must land before C7 (the memory keys) and C9. Nothing is switched on for a real deployment before C9: until then a node runs `plain` and a sealed one is a test configuration (`WithContentCipher` in `arbortest`).

## 16. Where the survey was wrong

The survey's `file:line` claims were checked against `aa9dab4`; each held (the binder's reads at `002_procs.sql:1029-1044`, `_blob_put` :346, `_maybe_close_session` :847, `_keep_outcome` :879, the fork's reads :4393-4395 and :4510, `params -> 'uses'` :4906, `heldSQL`, the memory store's equality, `session.external_id` in the listing, `AddTarget`'s literals, the absence of `SessionID` on `StepCommit` and `TurnStep`), with these corrections and additions:

- The survey says a step's entries could carry a session-bound seal. The table's own comment says entries are kept **byte-exact** (duplicate keys, a number's spelling): a step's entries are sealed whole, never parsed into a head, which §3.2 respects.
- `AppendEvents` reads `agent_id` (`002_procs.sql:2572`) from the event as the caller wrote it, a top-level field of the event row, not of its payload: control, no head needed.
- A session's **partition** is not in its id (placement is), so no id argument yields a partition-keyed scope; `SessionID` and the scope pair on the commit and every content write (§3.3, D4) exist for that, which the survey noted as a flag and §3.3 resolves.
- The survey leaves `agent.modules` open; Appendix A decides it as control, with a test that the sections hold only the modules' tagged configuration.
- The survey does not say `agent.path` is made of ids (`/{root}/…/{self}`, `001_schema.sql:131`): there is no session-relative handle for an actor today, which matters to Decision 5's option (b).
- `coding_approval.key` can embed the command's text; the survey marked it ambiguous; it becomes a keyed digest (C7).

## 17. Departures from the coordinator's rulings

1. **Ruling 3's mechanism** (a Go-computed keyed `ledger_blob.sha`): the first draft replaced it with deterministic sealing (AES-SIV) to avoid a contract change to the three procedures that compute the sha in SQL. The owner decided otherwise (D2, 2026-12-26): ruling 3 as written, random AES-GCM everywhere, the keyed digest computed in Go and stored beside the envelope, the three procedures taking it as an argument, and the plan survey's grid run before that wave. No departure remains.
2. **Ruling 4's mechanism** (new clear columns): clear head members inside the payload instead, because SQL already reads them there by name, so no procedure, view, plan or store schema changes. The projection's split uses a head member `held_n`, computed at seal time.
3. **Ruling 5**: the owner chose its (a), rewrite in Go at fork time, for everything (D3). Handles at the boundary pay a token scan on every session, session-local ids rewrite the kernel's identity model, and rekey at read is dropped; none is built.
4. **Ruling 3 applied to ArtifactStore refs** (the attachments brief's request) is adopted and costs the `Digester` seam of C6, which the coordinator's ruling did not anticipate (about twenty callers of `StateHash`/`ArtifactRef`).
5. **The sealed form names its scope** (the owner's question): the scope is in the value, with a check against the scope the row carries (no cache, D4) that it matches the row's session, rather than only in the associated data.
6. **Additions to the rulings:** the field tags, sealing the stream deltas, the pluggable seam of Decision 10 as two interfaces rather than `domain.Cipher` alone.
7. Rulings 1, 2, 6, 7, 8, 9, 10 and 11 are followed as written.

## 18. Left out, by choice

- **Integrity of the control columns** (signing statuses, positions and kinds against someone with write access): a separate project; the codec protects confidentiality, §5.
- **Converting a clear database to a sealed one**: the no-backwards-compatibility rule; delete and start (the first production release's migration path decides what it carries).
- **Sealing the catalog** (builds, prompts): author's code, not tenant content; an environment-wide `--seal-catalog` is possible later because the catalog is a plane with its own store.
- **Blind indexes** for `external_id`, label values and `note_key` as a rule: not built. The owner decided (D5) that those fields stay clear and that the detector (§14A) seals a flagged value and looks it up by keyed digest; the docs still tell authors never to put personal data in them.
- **Searchable, order-preserving or homomorphic encryption**: no.
- **A session-relative handle for actors** (Decision 5's (b)): not built; revisit only if forks become the common path.
- **The coding module's worktrees, process output and kept diffs** on disk, and the Docker backend's volumes: filesystem or volume encryption, outside the node's seams.
- **Process memory** (the search index, the context caches, an unwrapped key): stated in §1; no memory-protection scheme.
- **A search backend and an embeddings store**: their own briefs, under the pluggable pattern of Decision 10 and the rule of Decision 8.
- **Telemetry content**: opt-in and out of the codec's reach by design (§14).
- **A key the node never holds** (client-side encryption): a different product; the node holding the key is what lets it run the model on the content.

---

## Appendix A. The field list

C = content (sealed), K = control (clear), H = head (clear members of a payload, the rest sealed), S = already in the secret plane, **bold** = decided here (the survey called it ambiguous). Every table exists in the memory, SQLite and Postgres stores with the same columns.

### A.1 The kernel

| Table.column | Class | Why |
|---|---|---|
| session: id, app, release_version, status, created_at, closed_at, build, revision, partition, partition_mode, successor, predecessor, kind, fork_end, fork_rekey_one_pass, clock_offset_ms, origin_app, origin_partition, placement, archived_at, entry_agent, forked_from, fork_ids, archive, manifest, grants, caps, meter | K | identity, structure, accounting; the scope is derived from app, partition and origin |
| session.**external_id** | K | caller-chosen key, indexed and text-searched by the listing; the docs forbid personal data in it; clear by rule, and a value the detector flags is sealed and looked up by keyed digest (D5, §14A) |
| session.**labels** | K | filtered with `@>`, searched by value, stamped as `session.label.<k>` on telemetry; the docs forbid personal data in a label; a flagged value is sealed and looked up by keyed digest (§14A) |
| session.**params** | H | `uses` clear (read at `002_procs.sql:4906`), the rest C (the app's inputs) |
| session.**participants** | H | `id, role, subject, audience, scopes, joined_at, left_at` K (read by `@>`, `->>`), `name` C, sealed in place |
| session.**outcome** | H | `status`, `end_reason`, `successor.labels` K; `successor.params` and any other member C |
| agent: id, session_id, parent_id, path, definition_urn, status, epoch, lease_*, last_turn_at, turn_count, failed_turns, max_lifetime_at, created_at, closed_at, idle_secs, granted, meter, subtree, caps, state_release, name, ledger_head, out_pos, closed_pos, final_epoch, spawned_session_step, last_session_step, principal_kind, principal_participant, placement | K | |
| agent.**instance_key** | K | an app-chosen key in a unique index; the docs forbid personal data in it; §14A |
| agent.state | C | class `kernel.state`; whole |
| agent.**modules** | K | per-module actor configuration read by key (`modules ? 'http'`); a test asserts it holds only the modules' tagged configuration, as settings do |
| agent.projection, initial_projection | H | `status, phase, held_n, inbox, join` K; `summary`, `shown`, `held[]` C |
| message: seq, message_id, session_id, to_agent, from_agent, kind, deliver_at, trace_context, created_at, processed_*, withdrawn, placement, via, speaker | K | |
| message.payload | H | by kind, A.2; a user's text, a tool's result, a send's body are C; `terminate.reason`, a `heard` entry's `type`, a fact's `role` are H |
| ledger_blob.sha | K | the keyed digest of the plaintext (§6), computed in Go; equal digest, equal row |
| ledger_blob.body | C | random AES-GCM, class `kernel.body`; a step's entries whole, an outside payload with its head |
| turn_step: agent_id, session_id, epoch, step, processed, final, committed_at, pos, session_step, meter, entries_ref, placement | K | |
| turn_step.projection | H | as agent.projection |
| turn_step.notes | H | by note type, A.3 |
| ledger_event: pos, session_id, agent_id, epoch, kind, created_at, placement | K | |
| ledger_event.payload | H | by kind, A.2 |
| outbox_event: pos, agent_id, session_id, epoch, idx, kind, trace_context, created_at, pumped_at, for_whom, uncarried, prev_pos, speaker, payload_ref, placement | K | `for_whom` is `participant:<id>` or `role:<r>`: identity, control |
| binding.*; ledger_origin; write_end; actor_ledger; agent_open_turn; partition_erasing | K | |
| lifecycle_call: session_id, app, partition, revision, module_name, call_name, from_session, at_pos, as_of, attempted_at, actors | K | |
| lifecycle_call.successor | H | `labels` K, `params` C |
| lifecycle_call.export | C | a module's per-session export, class `kernel.export`; json byte-exact, sealed whole |
| session_subject (SQLite) | K | |

### A.2 Payload heads by kind

| Record and kind | Clear head | Sealed |
|---|---|---|
| message `terminate` | `reason` (bounded, validated) | any other member |
| `heard` entry (outbox or event) | `type` | the heard message's body |
| a session fact (participant facts, `participant_*`) | `role`, `subject`, `id` | `name` and the rest |
| `outcome` | `status`, `end_reason`, `successor.labels` | `successor.params`, any other member |
| event `spawn`, `instance_opened`, `forked`, `fork`, `imported`, `park` (`retry_at`), `unpark`, `cap_reached`, `clock_advanced`, `schedule_fired`, `tools_changed`, `skill_*`, `status`, `participant_*` | all (control) | none |
| event `model_failure`, `guardrail_*`, `intercepted`, `inbox`, `refused_at_door`, `approval_*`, `call_*`, `reply_invalid`, `memory_extracted`, `supervisor.*`, `context_fold_failed`, `turn_crashed` | `agent_id` where present | the rest |
| every other message, outbox and event payload (user text, tool results, sends) | none | whole, one JSON string |

### A.3 Step note types

| Note | Class |
|---|---|
| `arbor.state` | K; `digest` and `before` are keyed digests (C6) |
| `arbor.labels`, `arbor.bound`, `arbor.closed`, `arbor.activity` | K (ids and counts), rewritten by SQL on a fork as today |
| `loop.*` with counts or ids (`context_compacted`, `mark`, `pause_*`, `max_*`, `empty_completion`) | K |
| `loop.*` with text (`model_failure`, `call` excerpts, a held call's prompt, `note`) | H: ids and counts clear, text sealed; the table is `domain.NotePolicy`, one row per type, and the honesty test fails a type without a row |
| `memory.note` (a module's fact on a call) | the module's policy row |

### A.4 Catalog, directory, secrets

| Store | Class |
|---|---|
| catalog_build, release, revision, label, settings, draft, provider, connection_recipe, price_sheet, tunable, ingress, ingress_log, prompt, prompt_tag, spend | K (author's code and configuration, §1); `catalog_ingress.outbound` and `catalog_provider.body` hold no credential literal, which `domain.CheckNoNodeSecretRef` and the references rule already enforce |
| directory_identity: subject, audience, created_*, revoked_at, invited_at, redeemed_at, generation, invite_expires_at | K |
| directory_identity.**name**, **attributes** | C (env scope, class `directory.pii`) |
| directory_invite.code_hash, subject, … | K |
| secret_record | S |

### A.5 Modules

| Table.column | Class |
|---|---|
| memory_note: app, partition_id, session_id, placement, among, owner, written_by, call_id, version, updated_at, deleted, seq | K |
| memory_note.**note_key** | K (a name; the memory tool's description says it is never data; §14A) |
| memory_note.description, body | C, random; its `digest` (keyed, over description and body) is K and serves the no-op check |
| memory_call.result | C; `digest` is a keyed digest, K |
| artifacts_version: app, scope, kind, name, version, ref, bytes, mime, owner, created_by, posted_by, by_subject, by_role, session_id, placement, call_id, created_at, deleted | K; `name` is **K** (in a primary key and `scope LIKE`), documented as a name; `ref` is a keyed digest |
| artifacts_version.patch | C |
| coding_workspace: all columns incl. host_* | K; `remote` and `branch` are repository names (operational, K); `host_reason`, `host_save_cause`, `coding_owed_destroy.cause`, `coding_call.outcome` C (error text, read by Go only) |
| coding_approval.**key** | a keyed digest (K); the command's text is never stored |
| coding_wait.**pattern** | C; the other columns K |
| outbound_cursor: all but target | K; `target` moves to the secret plane (§14); `last_error`, `outbound_attempt.error` C |
| schedules_run, schedules_firing | K; `last_error` and `error` C |
| connections_state, status, wait | K / S (the verifier is already sealed by the node's cipher; tokens are in the secret plane) |
| quality_case, run, replay, grade, match: control columns (app, id, experiment, benchmark, prefix, origin_*, status, owner_*, probe_*, run, case_id, arm, eval, version, session, partition, gkey, mkey, monitor, matched_at, due_at, owner, lease_until, created_at) | K |
| quality_*.doc, and a match's error and reason | C, class `quality.doc`, with the row's table and id as data |
| quality_eval, benchmark, experiment, monitor, follow, counts | K (operator-authored matchers and judges); `quality_follow.labels` K |
| prefix blobs (ArtifactStore `quality~<app>~prefixes`) | C, through C5 |

### A.6 Seams outside the stores

| Seam | Content | Control |
|---|---|---|
| Ephemeral stream (`outbox:`, `deltas:`) | fields `payload`, `text` | `kind`, `epoch`, `for`, `at`, `prev`, `trace`, the stream ids |
| Ephemeral `context:` cache, `ctx.kv` hash | values | key and field names (a `kv` field name is app vocabulary, documented as control) |
| Ephemeral node events, fleet health, traces, metrics | none | all |
| ArtifactStore objects | every blob (state documents by digest, the archive file, exchange records, compaction and offload artifacts, `arbor:node` results, screenshots, uploads, artifacts-module documents, quality prefixes) | the ref (a keyed digest), the home, mime, creator, creation time; **description C** (sealed in place) |
| ArtifactStore `catalog.PackageHome` (app tarballs) | none (code) | all |
| Archive file | everything but ids, through the two decorators | |
| Outbound webhook | plaintext, by design | |
| Telemetry spans, logs, metrics | none by default; `content` mode is an opt-out | |

## Appendix B. SQL that reads inside a content column

| Where | Reads | Becomes |
|---|---|---|
| `_binding_types` :1029, `_binding_roles` :1040, `_deliver` :1063, `_stream_binding_of` :1211, `_stream_prev_search` :1232, `_stream_backlog_*` :1362-1935, `stream_backlog` :1939, `outside_since` :1968 | `body ->> 'type'` of a `heard` entry; `body ->> 'role'` of a fact | unchanged: `type` and `role` are head members (A.2); SQLite and memory match them in Go the same way |
| `_maybe_close_session` :847 | `payload ->> 'reason'` of the entry root's first `terminate` | unchanged: `reason` is a head member |
| `_keep_outcome` :879 | `outbox_read.payload ->> 'status'`; copies the whole payload to `session.outcome` | unchanged: the copy carries `status`, `end_reason`, `successor.labels` clear and the rest sealed; the sealed rest opens in Go |
| `_session_successor_call` :773 | `payload -> 'successor' -> params / labels` | unchanged: copies `params` as a sealed string into `lifecycle_call.successor`, opened by Go |
| `fork_session` :4393-4395, :4510 | events' `agent_id`, `child`, `retry_at` | unchanged: head members |
| `fork_session` :4551-4575, the views `turn_step_read`, `outbox_read` | `_fork_rekey` over state, projection, payloads, entries | head members unchanged (eager); every sealed value that can carry an id rewritten in Go at fork time with a new digest, handed to the store (§8.3) |
| `commit_step` :3151-3170, :3513, :3590-3610 | a terminate to `@end-session`'s body and `to`/`type`; `_blob_sha(body)` (becomes the digest argument) | `reason` is a head member; the digest of each blob row is computed in Go and handed in (§6) |
| `_undeliverable`/`_bounce` :721-755 | wraps `payload` into a new payload | copies the sealed value as a nested member; the bounce's own head is clear |
| `import_session` :4735-4895 | `_blob_sha(entries)`, `_blob_sha(payload::text)`, blob puts | the decorator seals each row under the importing scope and computes its keyed digest; the procedure takes the digests instead of hashing |
| `_remove_rows` :3830 | the garbage rule over `entries_ref`, `payload_ref` | unchanged: blobs are shared by keyed digest |
| `sessionlist.go:63-78` (held), `sqlite/sessionlist.go:35-47` | `projection -> 'held'` array length | `projection ->> 'held_n'` |
| `sessionlist.go:123,128,145,152` | labels `@>`, participants `@>`, `outcome ->> 'status'`, `external_id LIKE`, label values | unchanged: all control |
| memory store `store.go:151` | `cur.desc == w.Description && cur.body == w.Text` | compares the keyed `digest` column of description and body, not the sealed text |
| memory store `CopySession` :364 | `INSERT … SELECT description, body` | unchanged: the scope is the same, the class names no session |

## Appendix C. The kernel's methods

`in` content crosses into the store, `out` out, `both`, `ctl` control only (the test's classes).

| Interface | Methods |
|---|---|
| Sessions (16) | CreateSession both (params, participants' names, roots' state, projection, boots); GetSession out; ForkSession both (states, projections, params; the rekey of §8); ImportSession in (whole archive, re-sealed); FindSessions out; TallySessions ctl; ListPartitions ctl; SetCaps ctl; TerminateSession ctl; ArchiveSession ctl; DeleteSession ctl; OwedLifecycleCalls out (successor, export); DeferLifecycleCall ctl; AckLifecycleCall ctl; AdvanceClock ctl; MarkPartitionErasing ctl |
| Actors (6) | ListAgents out; GetAgent out; EnsureRootInstance in; TerminateSubtree, KillSubtree, Sweep ctl |
| Participants (3) | JoinParticipant in (name); LeaveParticipant, IdentifyParticipant ctl |
| Inbox (3) | InsertMessage in; PeekDue out; MessageByID out |
| Bindings (4) | ListBindings ctl; StreamBacklog out; MarkDelivered ctl; OutsideSince out |
| Claims (6) | ClaimAgent out; ClaimDue out; RenewLeases, ReleaseLease, WatchWork, WatchEvict ctl |
| Steps (3) | CommitStep in (recorded, notes, state, projection, send bodies, spawned agents); AppendEvents in; LoadSteps out |
| Ledger (4) | LedgerSince out; LedgerEvents out; SessionSnapshot out; ActorLedger out |
