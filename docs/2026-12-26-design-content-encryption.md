# Content encryption

Type: design. Status: proposed, for the owner's review. Not built. Size: **L** (ten waves, C1 to C10, §15). Public specs only.

The roadmap row "Content encryption" (P1, owner 2026-10-02, reaffirmed 2026-11-08) asks for a codec over the stores that encodes the content columns and nothing else, with the field list as the thing to get right once. This is that brief. It was written from a survey of every persisted column and every seam content crosses (Appendix A and B, checked against the code at `aa9dab4`; §16 lists where the survey was wrong) and from the coordinator's recommended rulings, which it follows except where the code showed a better way (each departure is named in its decision and collected in §17). Where this document and the code disagree, the code wins.

§1 is what the thing protects and what it does not. §2 what already exists. §3 the sealed form and the two ideas everything rests on (a clear head and a sealed rest; a scope per session). §4 to §14 are the eleven decisions, each with a recommendation, the alternatives and what they cost. §15 the build waves. §16 what the survey got wrong. §17 what departs from the coordinator's rulings. §18 what is left out. Appendix A is the field list by store; Appendix B the SQL that reads inside a content column and what each becomes; Appendix C the kernel's 45 methods classed.

## 1. What this protects, and what it does not

The goal is **content at rest, and in the ephemeral store, under a key the database does not hold**. Someone with a copy of the Postgres volume, a backup, the Redis memory, the S3 bucket or an archive file, and without the root key (`--master-key-ref`, or an embedder's key service), reads ids, kinds, positions, statuses, timestamps, costs and labels, and no user text, no model text, no tool result, no state, no memory note, no document. Destroying a partition's key makes what it sealed unreadable everywhere it was copied, backups and archives included: that is what makes erase real (`usecase/erase_partition.go` step 4 already destroys the key; today nothing is sealed under it but secrets).

It does not protect against: a node's own process (the key and the plaintext are in its memory, and so are the search index and the context caches); an operator who can call the API as an operator; someone who can **write** to the database and wants to move ciphertext between rows of one partition (§5 weighs this); the outbound webhook, which leaves the node by design; telemetry in `content` mode, an explicit opt-out (§14); the coding module's worktrees and process output on disk (volume encryption); the catalog (the author's code and prompts, not tenant content); and what a person writes into a **control** field (a label, an external id, a note key): Appendix A says which fields are control and why, and the docs tell authors never to put personal data there.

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

where `enc1` is the format version, `alg` the algorithm (`g` AES-256-GCM random, `s` AES-SIV deterministic, `c` chunked stream for blobs; an embedder's cipher names itself, §13), and `keyid` the key's id in the hierarchy, `<scope>#v<n>` (percent-encoded). In a `jsonb` column it is a JSON string. A reader needs nothing but the value and the key service: it finds the scope and version in the value, unwraps that key, and opens. It never derives a key from the row's session, so a ciphertext is **portable inside its scope**: SQL copies it across rows, columns and sessions (the binder's copy, a fork's copy, the memory module's `CopySession`) and it still opens. The associated data is the scope (taken from the key id), the key version and the column's class (§5), so a value that is copied into another class or another tenant's key does not open.

Because the value names its scope, a reader must not take the scope on trust where it knows better: when the row's session is known (it always is for a row of a session) the decorator checks that the value's scope equals `ContentScope(session)` (§3.3, a cache hit) and refuses `internal.content_scope` otherwise. Without that check a database writer could paste tenant B's valid ciphertext into tenant A's row and the node would open it as B's. The check is what the scope cache is for; without it the format needs no cache at all for reads.

The overhead is the prefix, the key id, a 12-byte nonce and a 16-byte tag: about 60 to 90 bytes a value. On a per-token stream fragment of a few bytes that is a memory cost, bounded by the stream's cap; a compact key handle (a short digest of the key id, resolved through the keys the node has loaded) is a later optimisation of the stream form only.

### 3.2 A clear head and a sealed rest

Postgres procedures read inside payloads (Appendix B): the binder reads a heard entry's `type` and a fact's `role`; closing a session reads a terminate's `reason`; an outcome's `status` is read and copied; a fork reads events' `child`, `agent_id` and `retry_at`; the session's start reads `params.uses`. A decorator above the store cannot satisfy them with sealed payloads, and rewriting the fourteen call sites of the stream procedures would move every plan the survey pins.

So a payload is stored as `{<members SQL reads, in clear>, "$enc": "<sealed rest>"}`, where the members that stay clear are named by a **policy table**, per record and kind, in `domain` and pinned by tests (Appendix A.2). A kind whose payload nothing reads inside is sealed whole as one JSON string; a kind that is wholly control (a spawn event, a park) is stored clear. A member sealed in place (`successor.params`) is a policy path. The decorator parses a payload only for kinds whose policy has a head, so the common payloads (a user's text, a tool's result, the model's items) are sealed with no parse. This replaces the coordinator's "clear columns precomputed at write" (§7 says why).

### 3.3 The scope of a session

`domain.ContentScope(Session)` is the scope a session's content is sealed under: an import's `OriginApp`/`OriginPartition` when set (so destroying the origin partition's key shreds its imports too, which `erase_partition.go` already finds by origin), else `app/<app>/partition/<partition>` for a session with a partition, else `app/<app>`. Fork and successor keep their origin's app and partition, so their scope is the origin's: a fork may share ciphertext with its origin.

How a **write** learns it. The session row carries `app`, `partition` and the origin, immutable for the session's life; a **scope cache** (an LRU in the decorator, keyed by session id, filled by `CreateSession`, `GetSession`, claims, and a read on a miss) answers every call that names a session. A call that names only an agent or a binding (`CommitStep`, `LoadSteps`) needs a session id the contract does not carry: add `SessionID` to `domain.StepCommit` (the runtime holds it, `turnRun.agent.SessionID`) and to `domain.TurnStep` (set by the store), which is also what the placement design's §3 asks (the commit's arguments carry what routes it). The store refuses a commit whose `SessionID` is not its agent's (`conflict`), with a contract test. A cache miss costs one `GetSession` outside the transaction, once per session per node lifetime; no round trip enters a transaction.

Content that belongs to no session sits in the scope its owner names: a memory note of a partition or the app, an artifacts-module document, a quality case or benchmark, a module's home (`quality~<app>~prefixes`, `artifacts~<app>~p~<partition>`, `artifacts~<app>~app`): `app/<app>/partition/<p>` or `app/<app>`, parsed from the home or carried by the row.

## 4. Decision 1: the key is per (app, partition)

**Recommended (the coordinator's ruling 1).** Content is sealed under a data key at the secret plane's existing scope `app/<app>/partition/<key>`, wrapped by the app's key, wrapped by the environment's, wrapped by the root; app-level content and a session with no partition use `app/<app>`. No new scope kind; the keys are made lazily on first write (`PutIf`: one winner on a race, as `makeKey` does).

Why not per placement, as the roadmap says: the default placer places by app, so a placement key is an app key, and erasing one partition would be a purge with no shredding (a backup of the partition stays readable). The placement design's "the partition is the tenant" is what the erase use case already acts on; the key follows the erasure unit. A fleet that places by partition gets the same key by construction.

Alternatives. *Per app*: simpler, no per-tenant erase. *Per session*: shreds one session, but a fork must re-seal everything, the key count follows the session count (millions), and a partition erase would destroy N keys. *Per participant*: Decision 8 on uploads.

Cost. One key record per partition in the secret plane (about 150 bytes); a node unwraps a partition's key once per `DefaultKeyTTL` (a secret-plane read, one per active partition per node per minute); the unwrapped key is held as a ready `cipher.AEAD`, not rebuilt per call. A destroy on another node reaches a cache within the TTL, or at once through the plane's watch (`EnvelopeCipher.Drop`). A write into a partition erased a moment before makes a new key; the old ciphertext stays unreadable (the erase's own sweep and `partition_erasing` already govern stray writes).

## 5. Decision 2: the associated data is the scope and the column's class

**Recommended (ruling 2).** The seal binds the scope, the key's version and a **class** string (`kernel.body`, `kernel.state`, `kernel.params`, `memory.note`, `quality.doc`, …), through `Cipher`'s `id` argument. A row discriminator (the row's id) is added **only where the row is never copied by SQL or moved between columns**: module tables written and read through Go (quality docs by `<table>:<id>`, coding waits, outbound text), and an artifact blob (class plus its ref, which keeps a fork's in-store `Copy` working, Decision 8).

Why not the session id. SQL moves ciphertext between rows and sessions: the binder copies an outbox payload into message rows for each bound actor in `_deliver`; a fork shares step blobs by reference and copies messages, events and agent rows; the memory module's `CopySession` is an `INSERT … SELECT`; blobs are shared across sessions by content. With the session id as associated data every one of those becomes a decrypt and a re-seal, the shared-blob design is gone, and `CommitStep` needs the session read this brief otherwise avoids. The `kernel.body` class is shared by the columns the binder moves a body between (blob, message payload, event payload), for the same reason.

What is lost, honestly. A party who can write the database can move a sealed value between two rows of the same class **in the same partition** (a message's payload onto another message, one session's entries onto another's) and the node will open it. Cross-tenant moves (§3.1's scope check and the tag) and cross-class moves fail. Session-id binding would stop the intra-partition move, but that party can already edit every clear control column (statuses, positions, who a message is to) which has the same effect on behaviour, so the extra binding buys little against someone with write access, and costs the design above. The write-access attacker is outside §1's promise; if the owner wants it inside, the answer is signing the control columns too, a separate and larger project (§18).

## 6. Decision 3: deterministic sealing for the ledger's blobs, keyed digests for artifacts

**Departs from ruling 3 in the mechanism, keeps its effect.** Ruling 3 makes `ledger_blob.sha` a keyed HMAC of the plaintext computed in Go. The code shows why that is awkward: `_blob_put(p text)` computes the sha **in SQL from the text it is handed** (`002_procs.sql:346`, `_blob_sha` :377), `commit_step` hashes each outside send's body for it (:3590-3610), and `import_session` hashes the archive's rows (:4735-4895); a Go-computed sha has to travel through the commit's arguments, which the rule against feature fields on `domain.Step` and the procedures' signatures make a contract change in three procedures.

**Recommended.** A ledger blob (a step's entries; an outside send's payload) is sealed **deterministically**: the same plaintext in the same scope seals to the same text, by an SIV construction (AES-SIV, RFC 5297, from a vetted library; candidates are Tink's `daead` and `secure-io/siv-go`, chosen in C1 on maintenance, licence and speed, never hand-assembled; the fallback if neither passes is a synthetic nonce from HMAC-SHA-256 of the plaintext under a separate subkey, with GCM, whose nonce-collision bound at 10^9 blobs per scope is below 10^-11). The unchanged SQL then hashes the sealed text: `sha = SHA-256(sealed)` dedupes identical content exactly as today, `ON CONFLICT (sha) DO NOTHING` keeps one row, a fork still shares by reference, the garbage rule in `_remove_rows` is unchanged, and `import_session` over a sealed row hashes the bytes the origin stored. The leak is the same as the HMAC sha's: a reader of the table learns that two blobs **of one scope** are equal, nothing across scopes (the subkey is per scope), and nothing about content. Messages and events, whose payloads SQL does not dedupe, are sealed with a random nonce, so equal short messages ("yes") are not visibly equal. The decorator picks the mode by destination: an outside send and an entries blob, deterministic; an actor-addressed send and every other column, random. The memory module's no-op write check (`cur.desc == w.Description && cur.body == w.Text`, `module/memory/store/postgres/store.go:151`) compares deterministic seals of one scope, so it works unchanged; a note's description and body use the deterministic mode for that reason only.

**ArtifactStore refs** (the attachments brief, `docs/2026-12-26-design-attachments.md` §10, input 1). `domain.ArtifactRef` is `art_` plus SHA-256 of the plaintext (`domain/artifact.go:24`): the name of an object in S3 and a clear column in `artifacts_version.ref` and in every `arbor.state` note, so it answers "does this tenant hold this file" for anyone who can list names and has the file. **Recommended:** a ref is `art_` plus HMAC-SHA-256 of the plaintext under the scope's MAC subkey (hex, the same shape and length, so no stored shape changes), and dedupe per home keeps working because the same plaintext in the same scope gives the same ref. The cost is that **callers can no longer compute a ref**: `domain.StateHash` and `StateRef` are called from the runtime, the fork, the import, the quality checks and `domain/check.go` (about twenty sites), and `ArtifactRef` from the stores. They take a `domain.Digester` (`Digest(ctx, scope, data) string`; `domain.PlainDigester` is SHA-256, for an unencrypted node), handed to the runtime and the use cases from the root like the clock. The `arbor.state` note's field is named `sha256` today; it is renamed `digest` in the same change (no alias), with the archive format and the golden file moving together. This is wave C6.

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

### 8.3 Recommendation: (c) for what has a position, (a) for the two snapshots; not (b)

(b1) pays the scan on every session to save it on forks, which are rare and read by few; (b2) is a different kernel. The mapping (b) wants already exists on the fork's own rows (`session.fork_ids` and `ComposeForkIDs`), which is why (c) needs no new data and no change to `domain.Step` either.

The two values with **no position** are the snapshots: `agent.state` and `agent.projection`, which a later step overwrites. They are rekeyed **at fork time in Go**: the decorator's `ForkSession` reads the origin's agents, decrypts, rewrites, re-seals and hands the result in `ForkCmd.States` (which exists) and a new `ForkCmd.Projections`; the store copies those instead of rewriting its own. That is O(agents), a few kilobytes each, and the fork still copies every row and blob without touching them.

SQL's views over a sealed body are a no-op by construction (a sealed text holds no token that equals an id: the base64url body is one unbroken run, and the prefix, the algorithm and the key id are separated by `.` and `#`, which no id token spans; the key id is the scope, which names an app and partition, never an actor); a test asserts it (`TestRekeyLeavesASealedValueAlone`) so a change of the sealed form cannot break it silently. Forks of forks compose through `ComposeForkIDs` as today.

Cost on the hot paths. A fork: unchanged for rows, plus O(agents) crypto. A read of a forked session: one rewrite per copied row after decrypt, what the SQL view does per read now, moved into Go. A session that is not a fork pays nothing. Tests that cover it, all of which must pass wrapped (Decision 6): `domain/fork_*_test.go`, `domain/coordtest/fork.go`, `forkrekey.go`, `forkstatenote.go`, `forkat.go`, `forkpoints.go`, `forkplan.go`, the model in `domain/coordtest/stress/model.go` (its `ForkSession`), and the `fork_session` plan survey. The stress model compares what the store returns, which is plaintext through the decorator, so it needs no change, only a run through the wrapped store.

## 9. Decision 6: where the codec sits

**Recommended (ruling 6).** A decorator at each seam, in the shape of `store/routed`: `content/kernel` (the kernel's eight interfaces), `module/<name>/sealed` for the memory, artifacts, quality, coding, outbound and schedules module stores, `content/ephemeral`, `content/artifact` and the archive writer (which needs none of its own: it reads through the decorated ledger and writes through the decorated ArtifactStore, so the file is sealed as one artifact; an import reads plaintext rows from it and the decorator seals them under the **new** session's scope, cost O(session), already the cost of an import). The package `content` imports `domain` only; a module's `sealed` imports `domain`, `module` and its own module; the root wires every decorator and is the one place that names a concrete store. The decorators are stateless but for the scope cache (immutable facts) and hold no key.

- **The honesty test** (`internal/boundaries`, `TestEveryStoreMethodIsClassedForContent`), beside `kernelClasses`: every method of the kernel's interfaces, every module store, the ephemeral store and the artifact store is classed `in` (content crosses into the store), `out`, `both` or `ctl` (control only), and the test fails on a method it does not name. Appendix C is the kernel's table.
- **Field tags** keep the classes from drifting from the structs: every field of a row struct that crosses a seam carries `content:"seal|head|clear"` (the way `arbor` tags classify settings; `TestTheConfigurationWalks` is the model), and `TestEveryRowFieldIsClassed` walks the structs and fails an untagged field. The decorator's per-method code is hand-written (reflection on the commit path is not worth its cost); a test compares each method's field list to the tags.
- **The contract suites run against the wrapped stores** on every implementation: `coordtest`, every module's `storetest`, `ephemeraltest`, `artifacttest`, each with the codec over memory, SQLite and Postgres. **The memory store is wrapped too**: the suite must prove the codec on the store that models failures, and a behaviour difference between the plain and the wrapped store is a bug in the codec. The suites' fault scenarios run wrapped, with the cipher itself failing (Decision 10).
- **A sealed store is sealed from the first byte or never**: a plain value read in sealed mode fails closed (`internal.content_unsealed`, naming the class), never returned as content.

## 10. Decision 7: cost, the hot path and the per-token deltas

**Measured** on this machine (Apple M5 Pro, arm64, Go 1.27, hardware AES; a throwaway benchmark outside the repo that builds the AES block and GCM per call as `EnvelopeCipher` does): AES-256-GCM seal of 64 bytes 315 ns, 4 KiB 1.1 µs (3.8 GB/s), 64 KiB 12 µs (5.5 GB/s), 1 MiB 200 µs (5.2 GB/s); HMAC-SHA-256 of 4 KiB 1.5 µs (2.8 GB/s). amd64 with AES-NI and PCLMULQDQ is the same order (several GB/s per core); it is **not measured here** and C1 measures it on the CI runners (arm64 and amd64) before the numbers are relied on. AES-SIV is two passes and is expected two to four times slower than GCM; C1 measures it and Decision 3's choice follows the number.

Per commit: three to six seals (entries, state, projection (sealed once, the same text stored on the agent and the step), send bodies, notes), the entries the biggest at 20 to 200 KiB: 4 to 40 µs of GCM, perhaps 100 µs deterministic. A model call is seconds; this is below the noise of the commit's round trip. Per turn start: decrypting the journal since the last compaction, at most about a megabyte: under a millisecond. A claim decrypts the pending messages and the resume steps. Key lookups are cached and ready as AEADs, so no key work lands in a transaction.

**Stream deltas are sealed.** They are the model's output before it is committed, they sit in Redis (capped by `DeltaMaxLen`, expiring by `StreamTTL`), and a Redis dump is as bad as a database dump. The cost is one 64-byte seal, about 0.3 µs, plus the scope lookup (a cache hit), against a Redis append of tens of microseconds. The `text` and `payload` fields are sealed, the names and the control fields (`kind`, `epoch`, `for`, `at`, `prev`, `trace`) are not, because the tail, the sweeper and `StreamPrev` read them. The envelope's overhead per fragment of a few bytes is a memory cost bounded by the cap (§3.1).

What is not free: reading a payload with a head parses it (kinds with no head are not parsed); a read of a forked session rewrites ids per row (Decision 5); a quality monitor and a gather decrypt every entry they match, which they already read; the wrapped contract suites run the Postgres suites twice, so the integration job grows, and a PR runs only what its change reaches (`scripts/affected`).

## 11. Decision 8: search, indexes, derived content, and blobs

**Search (ruling 9).** The artifacts module's BM25 index is built in process from decrypted bytes (`module/artifacts/search.go`, at most 256 entries) and never persisted, so it keeps working with no change, and **plaintext sits in the node's memory** while it is cached; the cache's size and signature rule bound it, and `content.search_index_ttl` (a new env-scope key, default five minutes) drops idle entries so plaintext does not stay as long as the node. The memory module has no persisted index: its window's index is one line per note built per window from `note_key` and the description, both read through the decorator after decrypt, at the cost of decrypting every visible note's description per window (small: a description is a line). The session listing's text search covers `id`, `external_id` and label values, which stay clear, and no sealed content, so a console search finds sessions by label and not by message text; message search is a feature the search brief may add, never by reading sealed columns in SQL.

**Embeddings (the brief drafted in parallel).** The rule this brief sets: a vector is **derived content** and is sealed like what it came from, under the scope of the thing it embeds, with a clear id and no clear text; a vector index that must be searched in SQL (pgvector) cannot be sealed and is therefore **not allowed at rest on a node that seals** unless it is the embedder's own pluggable backend (Decision 10), which then owns its protection; the built-in path is an in-process index built from decrypted vectors per scope, as the artifacts search is, with the same plaintext-in-RAM statement. Embeddings are known to leak much of their source text; treating them as clear is not an option.

**Blobs and chunked sealing** (attachments brief §10, input 3). An ArtifactStore blob (an upload, a screenshot, a document, an exchange record, a quality prefix) is sealed by a **STREAM-style chunked AEAD**, the construction of Hoang, Reyhanitabar, Rogaway and Vizár (2015) as Tink's streaming AEAD (AES-GCM-HKDF, `streamingaead`) implements it: a header with a random salt and nonce prefix and the self-describing key id of §3.1 (algorithm `c`); a per-blob key derived by HKDF from the scope's key and the salt; fixed segments of 1 MiB, each sealed with a nonce made of the prefix, the segment index and a final-segment flag, and the blob's class and ref as associated data. Properties: a range read decrypts only the segments it spans (the blob is stored as segments, so S3 range reads and a streamed download work, the plaintext offset computed from the segment index); a truncated or reordered blob is detected (the final flag and the index are in the nonce); a segment cannot be moved to another blob (the salt and ref are in the key and the data). A small blob is one segment; one format for all sizes. The recommendation is the library over a hand-written scheme: Tink's Go streaming AEAD if its reader-at API serves range reads (C5 checks this; if not, the same construction over the standard library's GCM with HKDF from `x/crypto`, written once in `content/artifact` with the construction's test vectors). 1 MiB segments make a 15 MiB attachment fifteen seals (about 3 ms) and a range read one.

Because a blob is named by its keyed digest (Decision 3), sealing it needs no deterministic mode: a second `Put` of the same plaintext in the same scope computes the same ref first, finds the object, and stores nothing. `Copy` from one home to another stays inside the store (no bytes through the node) when both homes are in **the same scope**, which is a fork's case and the quality case-keeping case (the blob's associated data is the scope, class and ref, none of which names the home); a copy across scopes is read, opened, sealed and written, and the contract says so (attachments brief input 2).

**Erasing a participant, and the blobs they uploaded** (attachments brief wave A7 deletes them by uploader). Today the participant's key is destroyed by `erase_participant.go` and their uploads stay. With per-scope keys: A7's deletion by `CreatedBy` remains the authoritative removal and works on sealed blobs unchanged (a delete by ref); what key destruction adds depends on the scope the upload is sealed under. **Recommended:** under the partition's key, like all session content (the session's own agents and forks read it with no further key), so a participant erase deletes the objects (A7) and a backup of the bucket from before stays readable until the partition's key is destroyed, which the erase documentation says. **Alternative, for the owner:** seal an upload under the participant's own scope `app/<app>/participant/<subject>`, so the participant's erase destroys the key and shreds the bucket's backups as well. Because every value names its own key (§3.1), nothing in the format blocks it; the price is that the uploader's key must exist for as long as anyone reads the file (a fork, a replay, a later turn), that destroying it breaks the transcript's reference to the file (a read answers `not_found.cipher_key`, which is the point), that `Copy` across a fork needs the participant's key, and that the scope check of §3.1 must allow a participant scope under the session's app. The brief builds the first and leaves the second as the owner's decision (§18).

## 12. Decision 9: key lifecycle

- **Rotation.** `EnvelopeCipher.Rotate` makes the scope's next version and keeps the old ones: new writes seal under the new version, old values open by the version in their key id. Re-encrypting old values is optional and is the command `arbor admin recrypt --scope` (wave C10): it walks a partition's rows with the decorator and rewrites each under the current version, bounded by a budget and resumed by a cursor like the consistency checker. Until then an old version stays in the secret plane; destroying a version before it is recrypted makes its values unreadable, so the command refuses to retire a version still named by a row it can find (the checker reports versions in use). Root rotation (`--master-key-ref`) rewraps keys, never content.
- **Destruction is erase.** A partition erase (`ScopeEraser`), a participant erase and a purge destroy keys as they do now; with content sealed, that makes every copy unreadable: the database, a backup, the archive files, the blobs, Redis. A purge of one session does not destroy its partition's key (other sessions use it): it deletes the rows and the blobs the garbage rule frees and its archive file, and what a backup holds of it stays readable until the partition's key goes. That is the exact statement the erase documentation makes; per-session shredding is not offered.
- **Backups and archives.** The archive file is sealed under the session's scope as one artifact; a destroyed key makes old archives unreadable, which is the point, and the retention story is "keep the key as long as you keep the archive". An import re-seals into the importing session's scope (the origin's partition for an import with an origin).
- **Availability.** A key service that is down makes sealing and opening fail `unavailable.cipher_key` (retryable), a commit fails retryable and the step is retried by the runtime as any store outage; reads under already unwrapped keys continue for the key TTL, and `content.key_stale_ok` (default off) lets a node keep serving reads with a key past its TTL while the key service is down.

## 13. Decision 10: the seam is pluggable (the owner's requirement, 2026-12-26)

**Requirement.** The codec and the key source are interfaces an embedder replaces through a `With…` option on the composition root, as `WithAuthenticator` does: a cloud KMS (AWS KMS, GCP KMS, Vault Transit) wrapping data keys instead of the built-in root key, or a different cipher entirely. The decorators, the policy tables, the honesty test and the classes stay Arbor's; only encryption and keys plug.

**Is `domain.Cipher` the seam? No, not alone.** `Cipher` (`Encrypt`/`Decrypt` by scope and id, an `Envelope` out) is right for the secret plane and stays, as `WithCipher`. It cannot be the content seam because content needs three things it does not have: a **deterministic** mode (Decision 3), a **keyed digest** (Decision 3: refs and state hashes) and **streaming** (Decision 8), and because a per-call remote `Encrypt` is too slow for the hot path (a KMS round trip is milliseconds; a delta is microseconds). So two new interfaces in `domain`, at two levels, both optional to replace:

1. **`domain.KeySource`**, the common plug (a KMS, Vault, an HSM): it hands out **data keys** and Arbor does the AES locally.

   ```go
   type KeySource interface {
       // DataKey returns the scope's key at a version (0 = current): 32 bytes,
       // its id "<scope>#v<n>", valid until Expires (a cache's bound).
       DataKey(ctx context.Context, scope ScopeKey, version int) (DataKey, error)
       // Subkey derives a purpose's key from the scope's (HKDF), so the
       // digest, the deterministic and the stream keys differ from the seal's.
       Subkey(ctx context.Context, scope ScopeKey, version int, purpose string) ([]byte, error)
       Rotate(ctx context.Context, scope ScopeKey) (version int, err error)
       Destroyer // Destroy(ctx, scope): erase is key destruction
   }
   ```

   A KMS adapter implements it by `GenerateDataKey` / `Decrypt` of a wrapped key kept in the secret plane's record (the plane keeps the wrapped bytes, the KMS the wrapping key) and a bounded cache. The built-in implementation is `secrets.EnvelopeCipher` (it already has `currentKey`, `unwrap`, `Rotate` and `Destroy`; it gains `Subkey`), so the default node needs no new code path. Option: `arbor.WithContentKeySource(domain.KeySource)`.

2. **`domain.ContentCipher`**, the whole replacement (a different cipher, a library that never exposes keys, a remote service that accepts its latency): `Seal(ctx, scope, class, plaintext, mode) (string, error)`, `Open(ctx, scope, class, sealed) ([]byte, error)`, `Digest(ctx, scope, data) (string, error)`, `SealStream` and `OpenAt` for blobs, and `Destroyer`; `mode` is `Random` or `Deterministic`. The built-in `content/cipher` implements it **over a `KeySource`** with AES-256-GCM, AES-SIV, HMAC-SHA-256 and the chunked stream, which is why plugging a key source is enough for a KMS; the default is `cipher.New(EnvelopeCipher)`. Option: `arbor.WithContentCipher(domain.ContentCipher)`, which, when given, replaces the built-in cipher and ignores a key source. The sealed text's algorithm field (§3.1) names the family, so a node refuses values from a cipher it was not given.

The secret plane keeps `WithCipher`; an embedder with one KMS passes it to both options (one adapter implementing `KeySource` and `Cipher`; a `secrets.CipherOver(KeySource)` helper is part of C1 so a KMS author writes only the key source).

**The contract suite** every implementation passes, in the shape of `auth/authtest` and `coordtest`: `domain/ciphertest` with `Run(t, open func(t) Harness)`, a `Harness{Source|Cipher, Rotate, Destroy, Clock, Faults}` and named groups, each a test that fails alone and says what to fix:
- seal and open round-trip every class, empty, large and binary; the same plaintext seals differently (random) and identically (deterministic) per scope, and never across scopes;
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

**The first boot, and the no-backwards-compatibility rule.** A node records the mode once, as a node-owned record at the environment scope (`content-mode`: `plain` or `sealed`, put if absent through `Plane.NodePutIf`, one winner; `domain.NodeSecretNames` gains it). A node of the other mode refuses to open the database, `conflict.content_mode`, naming the database to delete: the schema check's rule (`schema_check.go`: delete, never migrate); there is no table to compare because the schemas do not change (a sealed value is the same column's text). A plain value read in sealed mode fails closed (Decision 6). No code reads an old clear row into use; no conversion command exists for a clear database (§18). This does not end CLAUDE.md's "No backwards compatibility": the first production release's migration path stays its own work, and a sealed database is a thing that path must carry (a migration reads and writes through the decorator).

**Outside the codec (ruling 8).**
- *Outbound targets.* `outbound_cursor.target` holds a webhook URL and header literals (`module/outbound/module.go:568`: a run-time A2A push config's values are literals). They are credentials, not content: the module writes the literal values into the secret plane at the session's scope under names **it minted** and keeps the references in the row, and resolves only those, never a name a caller supplied (the comment's rule against resolving a caller's text as a secret reference stands). A partition erase removes them with the scope.
- *The webhook* sends plaintext: it reads the entry from the ephemeral stream through the decorator and so receives opened text; the module sits above the ephemeral codec, and leaving the node is the app's declared choice.
- *Telemetry.* The default `metadata` mode carries no content (checked: `telemetry/genai.go`; the fleet's trace store drops content unless `--trace-store-content`, while the node's memory store and the OTLP exporter keep it either way). `--exchanges-otel=content` is an **explicit opt-out of content protection** and the node says so: on a sealed node it is refused at boot unless `--exchanges-otel-content-unprotected` is given, which logs a warning at every boot naming the exporter; the fleet's shared store keeps refusing content. Error texts that copy a provider's or a tool's reason into a log line (`domain.Error.Reason`, `loop/exchange.go:406`) are a leak a test greps for with planted content in every sealed class.
- *Directory.* `directory_identity.name` and `attributes` are personal data: sealed under the environment's scope (class `directory.pii`, wave C9); `subject`, `audience` and the invite's `code_hash` stay clear (they are the sign-in's keys and are in tokens and logs by design). The directory is not placed and has no partition, so it has no finer key; `attributes` are matched by roles in Go after the read.
- *The catalog* (builds, releases, revisions, labels, prompts, ingresses, tunables, spend) stays clear: the author's code and prompts, not tenant content (§1).

## 15. Build waves

Every wave lands on `main` by pull request (not `store-fixes`: nothing here is a defect of the kernel; a schema is created fresh and no store's tables change, so the Postgres plan survey is untouched, and the integration run is dispatched on any wave that touches a store). Tests are written red first. Sizes: S under two days of a builder, M a week, L two. `CLAUDE.md`'s layout and import rules are edited in the wave that adds the package.

**C1 (M). The seam, the primitives and the suite.** `domain.KeySource`, `domain.ContentCipher`, `domain.Digester`, `domain.ContentScope`, the sealed text's form and parser; `EnvelopeCipher` gains `Subkey` and a ready-AEAD cache; `content/cipher` (GCM random, the deterministic mode after the library choice, the keyed digest, the chunked stream); `domain/ciphertest` (the suite and `Fake`); the options `WithContentKeySource` and `WithContentCipher`; `secrets.CipherOver`; the measurements (SIV and amd64) and the library decisions of Decisions 3 and 8 recorded in the PR. *Red first:* the suite against the built-in cipher and `Fake`. *Stores:* none. *Boundaries:* `content/cipher` imports `domain` and the chosen libraries, which are imported only there (`TestContentCryptoStaysApart`, like `TestJOSEStaysApart`).

**C2 (M). The classification and the skeleton decorators.** The `content` field tags, `TestEveryRowFieldIsClassed`, `TestEveryStoreMethodIsClassedForContent`, the payload policy tables (`domain.PayloadPolicy`, per record and kind, Appendix A.2 and A.3), `SessionID` on `StepCommit` and `TurnStep` (the stores set and check it, every store's contract test), the scope cache, `content/kernel` as a pass-through (identity codec) wired in the root, the wrapped contract suites running on the memory store. *Red first:* the two honesty tests and the policy table's test (every member a procedure reads, from Appendix B, appears in a policy). *Stores:* the three kernel stores, for `SessionID` only.

**C3 (L). The kernel's content.** Seal and open state, projection (the split with `held_n`, both SQL listings), params, payloads (messages, outbox, events, entries, notes), participants' names, outcome's successor, lifecycle `successor` and `export`; deterministic blobs; `content-mode` and the boot check. *Red first:* the wrapped `coordtest` on memory and SQLite, then the Postgres integration run and the stress harness on the wrapped store, a test that no sealed column's plaintext appears in a dump of the database (planted strings), and `TestRekeyLeavesASealedValueAlone`. *Stores:* kernel, three implementations; `sessionlist.go` in both SQL stores; no procedure change is expected (a change to `002_procs.sql` moves the plan survey and is a finding to raise).

**C4 (L). Fork, import and the archive.** The rekey rules of Decision 5: read-time rekey in Go for positioned rows, fork-time re-seal of state and projection (`ForkCmd.Projections`), import re-seals under the new scope, the archive written and read through the decorators (archive format version bumps), the garbage rule checked with shared blobs. *Red first:* every fork test of `coordtest` and `domain`, the stress model's fork runs and a fork-of-a-fork read, wrapped, on the three stores.

**C5 (M). The ArtifactStore.** `content/artifact`: blobs sealed by the chunked stream with class and ref as data, range reads, `Copy` rules (same scope inside the store, else read-seal-write), `Stat`/`List`/`SetDescription` (the description sealed in place; mime and creator clear), the archive file and exchange records through it, `artifacttest` wrapped on localfs and S3's fake. *Red first:* the stream's vectors (truncation, reorder, cross-blob) and `artifacttest` wrapped.

**C6 (M). Keyed digests.** `domain.Digester` through the runtime, `usecase` (fork, import, session step, state docs), the quality checks and `domain/check.go`; `ArtifactRef` and `StateHash` keyed on a sealed node and SHA-256 on a plain one; the note field renamed `sha256` to `digest`, with a console handoff note (`docs/console-handoff/<date>-state-digest.md`), the archive and golden files, the CLI and client. *Red first:* two scopes hold different refs for one document, and a fork and a compare still agree.

**C7 (M). The modules.** `module/<name>/sealed` for memory (description, body, call result sealed; `note_key` and the keyed `digest` clear; the no-op check by deterministic seal), artifacts (patch; the kind's `name` stays clear), quality (every `doc`, the per-column error and reason texts, the prefix blobs through C5), coding (`approval.key` replaced by its keyed digest, `wait.pattern`, the error texts), outbound (target to the secret plane, error texts), schedules (error texts); each module's `storetest` wrapped; the artifacts search statement and `search_index_ttl`. *Red first:* each module's storetest wrapped on the three stores.

**C8 (S). The ephemeral store.** `content/ephemeral`: stream `payload` and `text`, `ctx.kv` values, the context cache, the pump and the tail and the outbound reader reading opened text; `ephemeraltest` wrapped on memory, miniredis and Valkey. *Red first:* the delta path's test with a planted string, and the sweeper's reads of an all-sessions backlog.

**C9 (S). Telemetry, the directory and the surfaces.** The `--exchanges-otel=content` rule, the leak grep over logs and error reasons, the directory's sealed `name` and `attributes`, `--content-encryption` and the env settings with their schema words, the Overview's clear-node notice, the consistency checker's rule (it verifies by opening and reports a value that does not open as `unreadable`, never as missing, and never parses a sealed body), `docs/model.md` and `docs/configuration-model.md` sections, `CLAUDE.md`'s layout and rules, the erase documentation's statements of Decision 9. *Red first:* the checker with a destroyed scope's session.

**C10 (M, may follow later). Recrypt.** `arbor admin recrypt` (§12), the checker's version report, the retirement refusal. *Red first:* rotate, recrypt, destroy the old version, read.

The order is C1, C2, C3, then C4 and C5 in parallel, C6, C7 and C8 in parallel, C9, C10. Nothing is switched on for a real deployment before C9: until then a node runs `plain` and a sealed one is a test configuration (`WithContentCipher` in `arbortest`).

## 16. Where the survey was wrong

The survey's `file:line` claims were checked against `aa9dab4`; each held (the binder's reads at `002_procs.sql:1029-1044`, `_blob_put` :346, `_maybe_close_session` :847, `_keep_outcome` :879, the fork's reads :4393-4395 and :4510, `params -> 'uses'` :4906, `heldSQL`, the memory store's equality, `session.external_id` in the listing, `AddTarget`'s literals, the absence of `SessionID` on `StepCommit` and `TurnStep`), with these corrections and additions:

- The survey says a step's entries could carry a session-bound seal. The table's own comment says entries are kept **byte-exact** (duplicate keys, a number's spelling): a step's entries are sealed whole, never parsed into a head, which §3.2 respects.
- `AppendEvents` reads `agent_id` (`002_procs.sql:2572`) from the event as the caller wrote it, a top-level field of the event row, not of its payload: control, no head needed.
- A session's **partition** is not in its id (placement is), so no id argument yields a partition-keyed scope; the scope cache and `SessionID` on the commit (§3.3) exist for that, which the survey noted as a flag and §3.3 resolves.
- The survey leaves `agent.modules` open; Appendix A decides it as control, with a test that the sections hold only the modules' tagged configuration.
- The survey does not say `agent.path` is made of ids (`/{root}/…/{self}`, `001_schema.sql:131`): there is no session-relative handle for an actor today, which matters to Decision 5's option (b).
- `coding_approval.key` can embed the command's text; the survey marked it ambiguous; it becomes a keyed digest (C7).

## 17. Departures from the coordinator's rulings

1. **Ruling 3's mechanism** (a Go-computed keyed `ledger_blob.sha`): replaced by deterministic sealing of ledger blobs, because the sha is computed in three SQL procedures from the text they are given and a Go sha would be a contract change to each; the leak is the same (equality within one scope), and the memory store's no-op check works unchanged. If the vetted libraries fail C1's review, the fallback is a synthetic nonce, and as a last resort ruling 3 as written.
2. **Ruling 4's mechanism** (new clear columns): clear head members inside the payload instead, because SQL already reads them there by name, so no procedure, view, plan or store schema changes. The projection's split uses a head member `held_n`, computed at seal time.
3. **Ruling 5** is a hybrid of its (a) and (c); option (b), weighed at length at the owner's request (§8.2), is not recommended: handles at the boundary pay a token scan on every session, session-local ids rewrite the kernel's identity model.
4. **Ruling 3 applied to ArtifactStore refs** (the attachments brief's request) is adopted and costs the `Digester` seam of C6, which the coordinator's ruling did not anticipate (about twenty callers of `StateHash`/`ArtifactRef`).
5. **The sealed form names its scope** (the owner's question): the scope is in the value, with a cache-backed check that it matches the row's session, rather than only in the associated data.
6. **Additions to the rulings:** the field tags, sealing the stream deltas, the pluggable seam of Decision 10 as two interfaces rather than `domain.Cipher` alone.
7. Rulings 1, 2, 6, 7, 8, 9, 10 and 11 are followed as written.

## 18. Left out, by choice

- **Integrity of the control columns** (signing statuses, positions and kinds against someone with write access): a separate project; the codec protects confidentiality, §5.
- **Converting a clear database to a sealed one**: the no-backwards-compatibility rule; delete and start (the first production release's migration path decides what it carries).
- **Sealing the catalog** (builds, prompts): author's code, not tenant content; an environment-wide `--seal-catalog` is possible later because the catalog is a plane with its own store.
- **Participant-sealed uploads** (Decision 8's alternative): the owner's call.
- **Blind indexes** for `external_id`, label values and `note_key` (an HMAC beside a sealed value, so equality search survives sealing): not needed while those are control; the docs tell authors never to put personal data in a label, an external id, an instance key or a note key. **This is the owner's call**: the alternative is to seal `external_id` and drop its search, which costs the console's text search of sessions.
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
| session.**external_id** | K | caller-chosen key, indexed and text-searched by the listing; the docs forbid personal data in it (§18: the owner's call) |
| session.**labels** | K | filtered with `@>`, searched by value, stamped as `session.label.<k>` on telemetry; the docs forbid personal data in a label |
| session.**params** | H | `uses` clear (read at `002_procs.sql:4906`), the rest C (the app's inputs) |
| session.**participants** | H | `id, role, subject, audience, scopes, joined_at, left_at` K (read by `@>`, `->>`), `name` C, sealed in place |
| session.**outcome** | H | `status`, `end_reason`, `successor.labels` K; `successor.params` and any other member C |
| agent: id, session_id, parent_id, path, definition_urn, status, epoch, lease_*, last_turn_at, turn_count, failed_turns, max_lifetime_at, created_at, closed_at, idle_secs, granted, meter, subtree, caps, state_release, name, ledger_head, out_pos, closed_pos, final_epoch, spawned_session_step, last_session_step, principal_kind, principal_participant, placement | K | |
| agent.**instance_key** | K | an app-chosen key in a unique index; the docs forbid personal data in it |
| agent.state | C | class `kernel.state`; whole |
| agent.**modules** | K | per-module actor configuration read by key (`modules ? 'http'`); a test asserts it holds only the modules' tagged configuration, as settings do |
| agent.projection, initial_projection | H | `status, phase, held_n, inbox, join` K; `summary`, `shown`, `held[]` C |
| message: seq, message_id, session_id, to_agent, from_agent, kind, deliver_at, trace_context, created_at, processed_*, withdrawn, placement, via, speaker | K | |
| message.payload | H | by kind, A.2; a user's text, a tool's result, a send's body are C; `terminate.reason`, a `heard` entry's `type`, a fact's `role` are H |
| ledger_blob.sha | K | SHA-256 of the sealed text; equal sealed text, equal row |
| ledger_blob.body | C | deterministic, class `kernel.body`; a step's entries whole, an outside payload with its head |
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
| memory_note.**note_key** | K (a name; the memory tool's description says it is never data) |
| memory_note.description, body | C, deterministic (the no-op check) |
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
| `fork_session` :4551-4575, the views `turn_step_read`, `outbox_read` | `_fork_rekey` over state, projection, payloads, entries | head members unchanged (eager); positioned sealed rows rekeyed in Go after decrypt; state and projection re-sealed at fork time (§8.3) |
| `commit_step` :3151-3170, :3513, :3590-3610 | a terminate to `@end-session`'s body and `to`/`type`; `_blob_sha(body)` | `reason` is a head member; `_blob_sha` hashes the sealed text, which is deterministic |
| `_undeliverable`/`_bounce` :721-755 | wraps `payload` into a new payload | copies the sealed value as a nested member; the bounce's own head is clear |
| `import_session` :4735-4895 | `_blob_sha(entries)`, `_blob_sha(payload::text)`, blob puts | the decorator seals each row under the importing scope first; the sha is over the sealed text |
| `_remove_rows` :3830 | the garbage rule over `entries_ref`, `payload_ref` | unchanged: blobs are shared by sealed text |
| `sessionlist.go:63-78` (held), `sqlite/sessionlist.go:35-47` | `projection -> 'held'` array length | `projection ->> 'held_n'` |
| `sessionlist.go:123,128,145,152` | labels `@>`, participants `@>`, `outcome ->> 'status'`, `external_id LIKE`, label values | unchanged: all control |
| memory store `store.go:151` | `cur.desc == w.Description && cur.body == w.Text` | unchanged: both deterministic seals of one scope |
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
