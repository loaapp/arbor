# Chat attachments: photos and files on a turn

Type: design. Status: accepted, 2026-12-26 (the owner's rulings D12 to D14 are folded in, with D1 and D6 for encryption; §12 says which questions they answered). Nothing built by this document. Size: **L** in all (eight waves, §13), a first useful slice in **M** (A1 to A3). Public specs only.

Roadmap row: "Chat attachments" (P2 feature, owner, 2026-11-10) and "Large content by reference" (P2 design, same section). Where this document and the code disagree, the code wins. File references are to `main` at 2026-12-26.

The row asks for photos and files on a turn, an upload becoming an artifact the turn references, tools to receive it, and a root declaring whether it accepts them. Most of the plumbing exists and is half-used: a client can already upload a blob and name it on a message, and three providers already map image and file parts. What is missing is the middle: the model never sees the bytes of what a person attached. This brief says what exists (§1), then decides the open questions (§2 to §9), then the waves (§10).

## 1. What exists today

### 1.1 How a message carries content

- A message is `domain.Message` (`domain/message.go:32`) with an opaque `Payload json.RawMessage`. A user message's payload is `{text, artifacts?: [ref]}` plus the platform's speaker stamp. There is no typed content on a message; the loop builds an item from it when the message is consumed (`loop/window.go:200-225`).
- The model's conversation is `domain.Item` (`domain/items.go:74`), in the Responses API's shape. A message item's `Content` is a string or `[]Part` (`domain/items.go:221-241`). `Part` has `input_text`, `input_image`, `input_file`, `audio`, `output_text`, `refusal` (`items.go:56-68`), with `Image`, `File` and `Audio` as raw JSON "a string or an object", `Detail`, `Filename` and a cache breakpoint. So the vocabulary for an image or a file part exists in the domain.
- A tool result may carry parts: `domain.ToolResultParts` (`items.go:647-672`) accepts `{parts: [input_text | input_image]}` only, and `domain.ImageRef` (`items.go:677`) names an image by `{artifact, scope, mime}`, never by bytes.
- User items are built by `domain.UserText(...)` (`items.go:250`), a single text part. The loop's `withArtifactRefs` (`loop/window.go:230-246`) appends one text line per referenced artifact (`[artifact art_…: image/png, 1234 bytes, "description"]`, `artifactLine`, `window.go:248-258`). And `forModel` (`window.go:~387`) rebuilds every user item with provenance as `domain.UserText(render(it, v))`, which would drop any part that was not text. So today an attached photo reaches the model as a sentence.

### 1.2 The model gateway: images and files in provider requests

- `model.Capabilities` has `Images` and `Files` (`model/model.go:37-38`). Anthropic sets both (`model/anthropic/anthropic.go:126`), Responses sets both (`model/responses/responses.go:106`), Chat Completions sets `Images` only (`model/chat/chat.go:114`). I found no code that reads them: nothing refuses or degrades a request for a provider that lacks one. The gateway's "validate candidates against an agent's needs" (docs/model.md §17.3) does not include them.
- Anthropic maps `input_image` to an image block and `input_file` to a document block, from a URL, a file id or base64 (`anthropic.go:523-535`, `source` at `:540`). Responses maps image (URL, data URL, file id) and file (URL, file data, file id) (`responses.go:420-440`). Chat Completions maps image URLs and data URLs only; a file part is refused as invalid (`chat.go:534-546`). Bedrock has no provider here; it is reached, if at all, through an OpenAI-compatible or Anthropic endpoint of the fleet's gateway.
- Images in a tool result are mapped inside the tool-result block by Anthropic (`anthropic.go:407-420`) and Responses (`responses.go:299-310`) and by Chat Completions as well (`chat.go:476-480`).

### 1.3 The browser screenshot, end to end

1. `module/coding/browser.go:~272-285`: playwright-mcp's image result is put in the blob store, `Blobs.Put(ctx, Home(w.App), mime, bytes, …)`, under the coding module's own home, not the session's. The tool's result is `{parts: [{input_text}, {input_image, image: {artifact, scope, mime}}]}`.
2. The result item's output is the parts with the ref only (`loop/images.go:20-24`, `resultItem`), so the journal and ledger keep a handle.
3. On every model call `loop/request.go:41` runs `inlineImages` (`loop/images.go:30`): each result image's bytes are read from the store and replaced by a data URL; a blob that is gone becomes the text part `[image …: unavailable]`. The bytes are sent again on every call.
4. Only function-call results are walked. A user item's image part is not resolved by this function, and MCP tools' images are dropped before this: `tools/mcp/mcp.go:582` records `{mime_type, bytes: n}` and no data.

### 1.4 The artifacts module and the blob store

- Two things carry the name. The **artifacts module** (`module/artifacts`) keeps named, versioned documents of declared kinds, shared across a session, partition or app by home; docs/model.md's glossary keeps "artifact" for that sense and "blob" for the other. The **blob store** is `domain.ArtifactStore` (`domain/artifact.go:35-61`): content-addressed (`art_` plus the SHA-256 of the bytes, `ArtifactRef`), deduplicated per home, with a record (mime, bytes, description, creator, time), `Put/Get/Stat/SetDescription/List/Delete/Copy/DeleteSession`, on a local directory (`store/localfs`) or S3 (`store/s3`).
- The module's `read` tool reads an `art_…` ref of the session's blobs: a text blob's content, a binary one described and "not shown" (`module/artifacts/tools.go:336-371`).
- So an attachment could be a **blob** today and already is one. It could not sensibly be an artifacts-module document: those are named and versioned by the app's design, in a home that outlives a session (`artifacts.Home`), and nothing in a chat attachment is any of that.

### 1.5 The edge: upload, post, download

- Upload: `POST /v1/apps/{app}/sessions/{id}/artifacts` (`httpapi/server.go:870`, `putArtifact` `handlers.go:1262`): the body is the bytes and `Content-Type` the media type (any valid type; no allow-list, no sniffing), at most `MaxArtifactBytes`, default 15 MiB (`server.go:347`). The use case is `usecase.Blobs.Put` (`usecase/blobs.go:23`): the caller needs the grant `session.upload` (`domain/caller.go:49`; an operator and a service always have it), and the blob is stored under the session, created by the caller's subject.
- Post: `PostMessage` reads `payload.artifacts` of a `user_msg` and checks at most 32 refs, each stat-able in the session and readable by the caller (`usecase/post_message.go:204, 676-720`); `Caller.ReadsBlob` (`domain/caller.go:339`) lets a participant read what a participant or the caller uploaded, never an agent's or the platform's blobs. The JSON body of a post is capped at 1 MiB (`httpapi/errors.go:26`), so inline base64 could never carry a photo.
- Download: `GET …/sessions/{id}/artifacts/{ref}` (`server.go:871`), the same `ReadsBlob` rule.

### 1.6 Client, SDK, A2A, console, outbound

- `@arbor/client`: `session.send(text, { artifacts })` and `session.artifacts` (put, get) (`client/src/session.ts:78, 177`). CLI: `arbor session artifact add`, `arbor session send --artifact` (`cli/session.go:364-371`). SDK: a plain actor reads `m.body.artifacts`.
- A2A: `payloadOf` (`httpapi/a2a_rpc.go:374-410`) turns text parts into `payload.text` and data parts into `payload.data`; a `raw` or `url` part (A2A's FilePart) is refused with `ContentTypeNotSupported`, "not served yet". The A2A body is capped at 1 MiB (`a2a_rpc.go:50`). The other direction exists: a task's file-kind artifact is a part with a `url` to the node's artifact route (`docs/2026-11-07-design-a2a.md` §5).
- Console: docs/model.md says the composer has a paperclip that stores the file as it is picked; I found no call to the upload route in `web/src`, so treat it as absent until `ui` says otherwise.
- Outbound webhook: entries are the root's stream formatted; there is no attachment concept.

### 1.7 Limits, lifecycle, ledger

- Message: payload is JSON in the inbox row; the ledger carries payloads with refs, never bytes ("bytes never enter Postgres, Redis, or telemetry", `domain/artifact.go:9-12`). Blob: 15 MiB per upload. No per-session total, no count cap beyond the 32 on a message, no mime allow-list.
- Lifecycle: a purge deletes the session's blobs (`usecase/purge_session.go:304`, `DeleteSession`); an archive writes the archive file as one more blob in the session's home, and the user's blobs stay beside it until the purge (`usecase/archive_session.go:152`); a partition erase counts the blobs it purges (`usecase/erase_partition.go:131`). A fork copies no blobs and reads through its origin up a chain of eight (docs/model.md, the fork's section); an import writes the archive's state documents, and I could not tell from the code whether user blobs travel with an export: that is open question Q8.
- Model exchanges are kept as blobs under the `exchanges` tunable (`artifacts` is the default); if the recorded request were the one sent, inlined bytes would be stored a second time. §5.5 pins it.
- The encryption seam: `domain.Cipher` (`domain/cipher.go`) is what the content program's codec and the archive writer are "to encrypt through"; the roadmap's P1 row lists "artifact content" as content.

**In one line:** a person can upload a file and name it on a message; the platform checks the reference and tells the model it exists; no provider ever receives the bytes of a user's attachment; a tool can show an image to the model; A2A files are refused.

## 2. The rule

An attachment is a **blob the session holds, named by a message**. It is not a field of the kernel, not a new store, not an artifacts-module document. The upload path, the blob store, the grant and the lifecycle exist; this design adds: a declaration of what a root accepts, a typed reference on the message, the loop resolving a reference into a provider part, an offer in the other direction, and the edge's translations. Nothing is added to `domain.Step` or `CoordinationStore`. It follows the P1 rule of CLAUDE.md: the message is consumed by a step as it is today, and what the step commits (the user item with its references) is the item the journal already keeps.

## 3. Upload path

**Recommendation: upload then reference, as built; no inline base64 on a post.**

- Why not inline: the JSON body is 1 MiB (`errors.go:26`), base64 costs a third more, a retried post would resend the photo, the ledger would hold it, and the idempotent post (`Idempotency-Key`) would hash it. A reference is a 64-hex string, the upload is idempotent by content (same bytes, same ref), and the post stays small and cheap to replay. Alternatives: inline up to a small size (rejected: two paths to test and secure); multipart on the post (rejected: the post becomes a stream; the idempotency and the ledger's payload both want JSON). Prior art agrees on the shape for anything large: Anthropic's Files API and OpenAI's Files API are upload, then a `file_id` in the message; both also take base64 inline, and both are what apps use for small images only. Chat products (ChatGPT, Claude.ai, Slack, Discord) upload at pick time, show a progress chip and a thumbnail, and send the ids with the text.
- **A convenience, not a second path:** the A2A edge accepts a `raw` part (§9) and adopts it into a blob before the post exists; the client library's `send(text, { files })` uploads each, then posts the refs.
- **Large content** (the roadmap's "by reference" note): above 15 MiB the upload is two steps, ask for a target and put the bytes at a landing place, adopted at the door (checked, written as a blob, the landing copy deleted). Not wave A1; the ceiling stays 15 MiB until a use case asks (A8). One S3 `PutObject` of 15 MiB is fine; the 5 GiB single-put limit is no constraint.
- **Size.** Platform ceiling `MaxArtifactBytes` (15 MiB) stays; a root narrows it with `maxBytes`. A per-session total (`attachments.session_bytes`, default 256 MiB, settings key tagged `app`) stops a loop of uploads from filling the store; the upload is `limit.attachments` (429-class) beyond it. The 32 on a message becomes the root's `maxCount` with 32 as the ceiling.
- **Type.** Today any media type is stored. **Decided (owner, 2026-12-26, D12): the node keeps a ceiling list, a root declares within it, and the bytes are sniffed.** The ceiling list is an env-scope setting (`attachments.types`), the types no root may exceed; its default: `image/png`, `image/jpeg`, `image/gif`, `image/webp`, `application/pdf`, `text/plain`, `text/markdown`, `text/csv`, `application/json`. `image/svg+xml` and `text/html` are **off** it (§7); an operator may widen the list (office files, archives, audio, video), and a binary the model cannot read is useful only to tools. A root's `accepts.types` (§4) must lie within the ceiling, else the revision check refuses it. Upload sniffs with `http.DetectContentType` plus a magic-number table for PDF, PNG, JPEG, GIF and WebP; a declared type that contradicts the sniffed one is `req.invalid.attachment_type`.
- **Who may upload.** Unchanged: the caller resolved against the session, with `session.upload` (`Blobs.Put`); a role's grant decides, an anonymous caller only where the root's roles admit it. The upload route's size and type refusals happen before `Put`, so a refused body is never stored. The reference is checked at the post as today (`ReadsBlob`), and the post additionally checks the **root's declaration** (§4) against each blob's stat: type, size, count.
- **When the upload outlives the post.** An uploaded, never-referenced blob stays until the session's purge. Acceptable because of the session cap; an orphan sweep (blobs no message names, older than a day) is A8, only if the cap proves too coarse.

## 4. A root declares what it accepts

The roadmap row: "a root declaring whether it accepts them." Where: the actor's definition, beside `participants` and the inbox control, because acceptance is behavior the implementor chooses and the loop and the edge both read it.

```ts
agent('support').accepts({ types: ['image/*', 'application/pdf'], maxBytes: 8 << 20, maxCount: 5 })
```

- **Decided (owner, 2026-12-26, D12).** A root declares `accepts` (`types`, `maxBytes`, `maxCount`); **declaring none refuses**. `domain.AgentDef.Accepts` (`{Types []string, MaxBytes int64, MaxCount int}`; nil means **none**). The post refuses an attachment to an actor that declares none, `req.invalid.attachments` with the field `payload.attachments`, saying which types the actor accepts (the refusal is a sentence an implementor can act on). This changes today's behavior, where any actor takes refs; there is no stored data and no compatibility to keep (CLAUDE.md), and the plain actors' tests change with it. The declaration lies within the node's ceiling list (§3).
- The declaration is also read **at revision check** (`catalog.CheckRevision`), which **refuses** a declaration the app's model cannot take (owner, D12): a root that accepts `image/*` while its model policy has a candidate whose provider lacks `Images`, or accepts `application/pdf` with a candidate lacking `Files` (and no converter plugged for the type, §15.3), or accepts a type outside the node's ceiling list, fails the check with a finding that names the root, the type and the candidate. This makes `Capabilities.Images/Files` finally read, and is better than a refusal in the middle of a conversation. Chat Completions candidates fail a PDF root and the message says so.
- A per-ingress narrowing (a public ingress accepts fewer types than the operator console) is a setting, `ingress.<name>.attachments`, tagged `app`; the intersection rules. Not wave A1.
- A session-level opt-out follows from the inbox control already: a refused role gets no message at all.

## 5. Message model

**Recommendation: a typed list on the user message's payload, and parts on the user item the loop builds; not a new item type, nothing on the step.**

### 5.1 On the message

`payload.attachments: [{ref, name, mime?}]` replaces `payload.artifacts: [ref]`. The rename is the point: "artifact" is the artifacts module's word (docs/model.md's glossary), the field now carries a filename, and the CLAUDE.md rule is no alias, so it lands everywhere in one change: `PostMessage`, the loop, the SDK's `user_msg` body, `@arbor/client`, the CLI (`session attachment add`, `send --attachment`), the permission recipe in `cli/init.go` and `docs/agent.md`, docs/model.md, and a note for the console under `docs/console-handoff/`. `name` is the person's filename (sanitised: no path, at most 255 bytes, control characters removed) and is **per message**, not on the blob: the blob is content-addressed and deduplicated, two files of one content with two names are one blob and two references. `mime` on a reference is a display hint; the blob's recorded type decides.

This is content: the name and the list ride in the payload, so the content encryption design covers them as it covers the text.

### 5.2 On the item

When the loop consumes the message (`loop/window.go`'s item builder), the user item becomes: the text part; then per attachment, one `input_image` part (an image type) with `image: {artifact, scope, mime}` (the existing `domain.ImageRef`, extended with `name`), or one `input_file` part (a PDF) with `file: {…}` and `filename`; text types become a text part (§6). Only references are in the item, so the journal, the step's state and the ledger hold handles (as the browser's screenshot does), never bytes. The one-line `[artifact …]` text stays as the fallback text part for a provider that cannot take the type, and for a ref that is gone (`unavailable`).

Two code points this changes: `forModel` must keep a user item's parts when it renders provenance (it rebuilds the item from a string today, `window.go:~387`), and `inlineImages` becomes `resolveAttachments`: it walks user items as well as results, handles `input_file`, and consults the provider's capabilities (§6).

### 5.3 Why not an item type, and why not a part on the message

An `attachment` item type would put a thing in the conversation that is not one of the model's turns, and every provider mapping would have to learn to fold it into the neighbouring user message. The inbox message has to stay opaque to the kernel (it reads neither payload nor items), which is the reason the typed list rides in the payload and the typed parts in the item. The five things a step commits are unchanged: the message consumed (with its payload), the recorded call's result (the model's reply), messages sent, withdrawals, the new state; the item the loop derives is already part of the state/journal.

### 5.4 Fork, archive, replay

A replay reads the journal's items, with handles; `resolveAttachments` runs per call and applies §6.2's turn rule to the journal, so a replay of a model call that happened with bytes asks the store again; a blob missing at replay time reads `unavailable` and the quality module sees the difference (a replay's blob reads are the fork's reads through the origin, which exist today). Archive keeps the references in rows; the blobs wait for the purge as now.

### 5.5 The exchange record

The model's recorded exchange (request and response, `domain.ExchangeMIME`) must record the request as the references form, with a part of `{ref, bytes, sha256}` where the bytes would be. A test in A2 pins it: a turn with a 1 MiB image leaves no blob bigger than the text exchange. Otherwise every call stores the photo again.

## 6. The agent's view

### 6.1 Per type and per provider

| Type | Anthropic | Responses | Chat Completions |
|---|---|---|---|
| image (PNG, JPEG, GIF, WebP) | image block, base64 source | `input_image` with a data URL | image URL, a data URL |
| PDF | document block, base64 | `input_file` with `file_data` | not carried: text note |
| text, markdown, csv, json | text part (inlined) | text part | text part |
| anything else | the one-line note, read by a tool | same | same |

Text types are **inlined as a text part by the loop for every provider**, framed `[attachment name.csv, text/csv, N bytes]` with the content, up to a cap (`attachments.inline_bytes`, default 64 KiB; beyond it the head and a note that `read` reaches the rest). A model that cannot see a type never gets a broken request: the fallback text part says what the file is and which tool reads it. The node ships no PDF, office or OCR converter: a type a model cannot take goes through the **converter** an embedder plugs in (§15.3), and with none plugged it degrades to the note.

Provider hooks and detail: `detail` on an image part comes from a setting (`attachments.image_detail`: `auto`, `low`, `high`) for OpenAI-style providers; Anthropic has none. An image above a provider's size limit (Anthropic 5 MB per image, 8000 px a side; OpenAI 20 MB) is refused by the provider with an error today the loop would park on; the resolver checks the blob's size against the provider's declared limit (a `Capabilities.MaxImageBytes`, `MaxFileBytes`, filled from the providers' documented limits and overridable per endpoint) and degrades to the note instead, and the post's refusal at the root's `maxBytes` should be set below it. A downscale in the node is not proposed (an image library on the request path); a client resizes before upload, as chat products do.

### 6.2 Which attachments carry bytes: the turn they arrive in, then an index entry

**Decided (owner, 2026-12-26, D13): follow Claude Code.** The first draft's "last three
attachment-bearing messages" window is dropped.

- **During the turn.** An attachment's bytes ride **every model call of the turn it arrived
  in**: the call that first sees the message and every call after it in the same turn (each
  tool round), so the model has the file while it works on it.
- **After the full turn.** When the chat turn is over, the bytes are replaced by an **index
  entry**, one line per attachment (`[attachment name.png: image/png, 1234 bytes, ref art_…,
  turn 3]`), and the agent brings the content back **with a tool**: `read` (§8) with the ref
  returns the image or file part, or the text up to its cap. The entry is the loop's index of
  what exists and how to recall it, the same idea as the memory module's index of notes: what
  is not in the window is named, and recalled on demand.
- **Large tool results get the same treatment.** A tool result above a threshold (a setting,
  `attachments.result_threshold_bytes`, tagged `actor`, default 32 KiB; its name and home are
  settled with the settings walk in A2) is put in the blob store when it is produced, as the
  browser's screenshot is (§1.3), the turn's calls see it in full, and after the turn the
  window holds an index entry naming the ref; the journal holds the reference only. This also
  ends today's resending of every screenshot on every call of a long conversation.
- **It is a function of the journal, not a rewrite.** The journal keeps the reference parts
  (§5.2); `resolveAttachments` decides per call, from where the current turn starts, whether a
  part resolves to bytes (this turn) or to its index entry (an earlier turn). A replay and a
  fork apply the same rule to the same journal, so they send what the original sent.
- **The prompt-cache breakpoint** goes on the last part of the **last attachment** of the
  current turn (`promptCacheBreakpoint`), so Anthropic's cache covers the photo and everything
  before it for the rest of the turn; the bytes are byte-identical across the turn's calls
  (§6.4).

**An interaction to flag: the history changes at a turn boundary.** At the end of a turn the
messages that held bytes now hold index entries, so the request's prefix changes at the first
such message. Two effects, both once per boundary and neither per call:

1. **The prompt cache misses once.** The first call of the next turn rebuilds the cache from
   the first changed message on; every later call of that turn hits it again. The first draft
   paid this once per slide of the window; this pays it once per turn that dropped an
   attachment.
2. **Bound thinking blocks of earlier turns are refused.** Anthropic's reasoning on Fable 5.1+,
   Opus 5.5, Sonnet 5.5 and the other models that bind is bound to the content before it:
   a request in which anything before a thinking block changed is refused with "The block is
   bound to a different conversation". The loop journals the tail a bound response followed
   (`run.keptTail`, `loop/generate.go`), so that tail is where the bytes were, and the change
   from bytes to an index entry is exactly such a change. The existing fallback handles it
   (pull request 34, `model/anthropic`): on that 400 the provider asks once more with
   `thinking.block_binding.prefix_mismatch_behavior: drop_block` and the
   `thinking-binding-controls-2026-08-01` beta header, and the API drops the thinking blocks
   that fail the check. The cost is one refused request and a retry at the first call of the
   next turn (not every call: after the retry the prefix is stable), and the earlier turns'
   reasoning is not carried forward; their text and tool calls are. That fallback takes
   adaptive thinking only, which is what the binding models run with.

**The wave owes a test (A2): `TestAttachmentTurnBoundaryDropsBoundThinking`** (in `loop`, with
the scripted Anthropic server of `model/anthropic/binding_test.go`): a turn with an image and a
bound thinking response; the next turn's first request carries the index entry where the bytes
were, the scripted server refuses it with the bound-block message, the provider retries once
with `drop_block`, the turn completes, and later calls of the turn send no retry. It also
asserts that the second call of the **same** turn still carries the bytes and the prefix is
byte-identical (the cache hit), and `make live` runs the same walk against Anthropic before
the merge word on `loop/` or `model/` (CLAUDE.md).

### 6.3 Tokens and cost

Cost needs no new accounting: the meter counts the provider's reported usage, and an image's tokens are in the input tokens (`model/cost.go`). The two things that need an estimate are the **window's budget** (does this fit before the call) and the **price preview**: a function `attachmentTokens(mime, bytes, dims)` per provider: images by dimensions read from the header (Anthropic about width × height ÷ 750, clamped; OpenAI by tiles), PDFs by a per-page estimate from the PDF's page count (a header scan, no render), text by length ÷ 4. It errs high; the provider's usage replaces it after the call (the meter already settles on actuals). Telemetry gets the estimate and the mime class only (§11).

### 6.4 Repeat sends, provider file ids, caching

- **Recommendation: send the bytes each call, from the store; no provider file ids in v1.** A provider file id belongs to one provider's account and retention, expires on its schedule, does not survive a fork's re-routing to another provider, and moves the user's content out of the encryption design's reach (the provider holds it at rest under its own keys until deleted). It saves upload bandwidth, which at 15 MiB from the node's own store is not the bottleneck; the model's input tokens cost the same either way.
- **Prompt caching** does the real saving: the attachment sits at a stable place in the prefix (its message) and a `promptCacheBreakpoint` goes on the last part of the last attachment of the current turn (§6.2), so Anthropic's cache covers the photo and the conversation before it for the turn's remaining calls. The bytes must be byte-identical across calls (the same blob, the same base64), which `resolveAttachments` guarantees by being a pure function of the ref.
- A later optimization (A8), only if measured: an endpoint-scoped file-id cache in the ephemeral store keyed by `(endpoint, sha256)` with a TTL under the provider's retention, falling back to bytes when the id is gone. Owner's call; the decision above stands without it.

## 7. Security

- **Content type is not trusted.** Sniff on upload (§3); the stored type is the sniffed one. A mismatch is refused, not corrected.
- **SVG and HTML.** Off the node's ceiling list (§3): providers do not take SVG as an image, and both are script carriers when served. If an operator adds them to the ceiling list and a root names them, they are stored but never sent to a model as an image, and the download route serves any type with `Content-Disposition: attachment`, `X-Content-Type-Options: nosniff` and `Content-Security-Policy: sandbox; default-src 'none'`; an inline display is the console's own render of an allow-listed raster type only. PDFs likewise download, the console embeds nothing active. "Sanitising" an SVG (stripping scripts) is not proposed: a sanitiser is an attack surface of its own and the answer to "I need SVG" is that a root accepts it as a download-only type.
- **Count and size.** Per upload (§3), per message (`maxCount`), per session (`attachments.session_bytes`), and the existing request rate limits apply to the upload route; a decompression bomb is not a concern for the node since it never decodes an image (only the header's dimensions are read, bounded to the first 64 KiB).
- **URL attachments.** Only A2A's `url` part (§9) and only where the ingress allows it (`fetch_urls`): fetched through the egress guard (`module/coding`'s `egress`, the same one `module/outbound` uses), https only, redirects re-checked by the guard, a size cap on the stream (stop at the root's `maxBytes + 1`), a timeout, no cookies and no credentials. The fetched bytes are adopted as a blob at the door before the message is committed, so a replay never reads a URL (the roadmap's "adopts it at the door").
- **A scanning hook.** `domain.AttachmentScanner`, `Scan(ctx, name, mime, data) error`, optional, set with `arbor.WithAttachmentScanner`, called on upload before `Put` and on a fetched part before adoption; a refusal is `req.invalid.attachment_refused` with the scanner's reason. Arbor ships none. **Malware scanning is out of scope**: the node never executes an attachment and tools that open one run in the workspace's sandbox, so the hook exists for a deployment that must, not as a promise. The same applies to prompt injection in a document or an image: attachment content is untrusted input like any user text, no more and no less, and the guardrails (`domain/guardrails.go`) are where a deployment answers it.
- **Access.** Reads follow `ReadsBlob`. The one change §8 makes (an offered blob readable by participants) is an explicit act of the actor, recorded on its message, never a default.
- **The erase and purge paths** remove attachments (and §10's participant-key setting makes the erase of a participant destroy a key): purge's `DeleteSession` (`purge_session.go:304`) already; a participant's erase (`usecase/erase_participant.go`) must also delete blobs that participant created in sessions they were in, which I did not find it doing; a test pins both (A7).

## 8. Tools: receiving and producing a file

**Receiving.**

- The artifacts module's `read` tool takes an attachment's ref (it already reads the session's blobs). For an image it returns a **tool result part** (`input_image` with the ref, the browser's mechanism, §1.3) so the model sees the photo again; for a PDF an `input_file` part; for text its content up to the cap; anything else its description. This is the recall tool of §6.2: how the model reaches a photo, a file or a large tool result from an earlier turn, and it ships with A2, since the index entries depend on it.
- A plain actor (code) reads `m.body.attachments` (typed in the SDK) and the blob through the artifacts module's call or `ctx` helper; nothing new.
- The coding workspace: the agent often wants the file in the tree (a CSV to analyse, a screenshot to compare). A `ws_import` operation: copy a session blob into the workspace at a relative path, through the module's `Blobs` dependency; a local engine writes it, a remote one sends it to the daemon as a file write (the daemon's `workspace/1` already has a write). It is subject to the workspace's path rules and size limits, a held call is not needed (it writes inside the tree only). Size **S**, after A3.

**Producing.**

- The need: the coding workspace writes a file (a report, a chart) the person downloads. The path: `ws_export <path>` (and the SDK's `ctx.attach(bytes | ref, {name, mime})` for code) puts the bytes in the blob store under the session and returns a ref, and the actor's **reply** names it: the outbox's entry carries `attachments: [{ref, name, mime, bytes}]` beside its text.
- **Visibility.** Today a blob created by an agent is the journal's, not a participant's (`ReadsBlob`: `CreatedBy` must be a participant's subject). An actor's explicit offer must change that, narrowly: an artifact record gains an `Offered` flag set by `ArtifactStore.Offer(ctx, home, ref)` (a method on the store, with the memory, local and S3 implementations and the contract suite, and the chaos decorator), and `ReadsBlob` admits an offered blob to anyone who may read the session. The flag is on the blob record, which is a store's own field, not on `domain.Step`. Alternative considered: derive the right to read from the ledger (the ref is named in an outbox entry the caller may see): correct but a ledger search on every download. Recommendation: the flag.
- The **download route** is the existing one (`GET …/artifacts/{ref}`), with the response headers of §7 and the stored filename from the message or the offer's `name` in `Content-Disposition`.
- MCP and other tools' own files: `tools/mcp/mcp.go:582` drops an image result's data. A5 stores an MCP tool's image content as a blob and returns an image part, as the browser does, with a cap, so any MCP server that returns an image reaches the model.

## 9. The edges

### 9.1 A2A

- **FilePart** (`raw` base64 or `url`, `filename`, `mediaType`) on a user message: `raw` is adopted into a blob (declared type checked against the sniffed one, the root's `Accepts` applied) and becomes `payload.attachments`; `url` only where the ingress sets `fetch_urls` (§7), else `ContentTypeNotSupported` as now. The A2A body cap (1 MiB, `a2a_rpc.go:50`) is lifted per method for SendMessage to the root's `maxBytes` plus a third and a margin: a streamed read that stops at that, never `io.ReadAll` of an unbounded body. A raw part larger than that is the client's cue to send a `url` to a place of its own, or to use the upload route, which an A2A client with a bearer token can call too.
- **DataPart** stays what it is: `payload.data`, JSON, never a blob. A DataPart is structured data for the actor's code, not a file.
- Out: a reply's `attachments` become FilePart parts: `raw` up to a small size (256 KiB), else `url` to the download route with the A2A client's token (as the task's file-kind artifacts do), `filename` and `mediaType` set. The card says what the root accepts: `defaultInputModes` from `Accepts.Types` (docs/2026-11-07-design-a2a.md §3).
- A task's own artifacts (`ctx.task.artifact`) are unchanged: they are the artifacts module's documents.

### 9.2 The outbound webhook

An entry carries `attachments: [{ref, name, mime, bytes, sha256}]` and never bytes; the receiver fetches with the download route and a token it holds, or (later) from a signed URL minted for the entry (A8, with the large-content landing place). The signature covers the entry as always; a formatter (`Deps.Formats`) may drop them.

### 9.3 `@arbor/client` and the SDK

- Client: `session.attachments.put(file | Blob | bytes, { name })` returns `{ref, name, mime, bytes}`; `session.send(text, { attachments })` takes those; `session.send(text, { files })` uploads and posts in one call, retrying the upload by content, so a lost reply leaves no duplicate. `session.attachments.url(ref)` and `.get(ref)` for a download. A message read back carries `attachments` with `name` and `mime`, so a UI renders without a second call.
- SDK: `agent(...).accepts({...})`; `m.body.attachments`; `ctx.attach(...)`; the `user_msg` body type. The lint rule that checks a bundle's `uses` reads `accepts` for a coding workspace subagent (a `ws_import` needs it).
- CLI: `arbor session attachment add|get|list`, `arbor session send --attachment <ref>` (the old `artifact` verbs are renamed, not aliased); every leaf takes `--json` and an example line; `add` is `ask` and `get` and `list` are `allow` in the permission recipe.

### 9.4 The console

A handoff note under `docs/console-handoff/<date>-attachments.md` for `ui`, not this brief's work: the composer's paperclip, drag and drop and paste (a pasted screenshot is the commonest attachment), a chip per file with name, size and a thumbnail from the download route for raster types, progress, and the root's `accepts` shown as the picker's filter (read from the app's described surface); the transcript shows attachments by name with a download link; the ledger shows the references and sizes, never the content; an operator reads any blob (`sessions:read_all`). The deep link of every view stays (owner, 2026-11-26).

## 10. Content encryption: attachments at rest

This section defers to the content-encryption brief
(`docs/2026-12-26-design-content-encryption.md`, accepted 2026-12-26), which decided the three
inputs this brief gave it, and restates only what attachments need.

1. **The key** (its D1): one key per (app, partition), the same key as the session's other
   content; there is no placement key. A blob is sealed under it by default.
2. **The ref is a keyed digest** (its D2): `art_` plus HMAC-SHA-256 of the plaintext under the
   scope's MAC key, in hex, the same keyed digest that names the ledger's blobs. A dedupe holds
   inside an (app, partition) and a hash of a known file means nothing outside it.
   `ArtifactRef(data)` stops being a pure function of the bytes: it moves to a
   `domain.Digester` handed from the root (its wave C6), and every caller of the pure function
   (the quality module's case keys among them) takes the digester. Values are sealed with random
   AES-GCM nonces, never deterministically: the digest, not the ciphertext, carries equality.
3. **Chunked, ranged sealing** (its Decision 8, wave C5): a blob is sealed in 1 MiB segments
   (a STREAM-style construction over the standard library's AES-GCM, the class and ref in the
   data), so the ranged read of §15.1 (`GetRange`) decrypts only the segments it spans and a
   truncated or reordered blob is refused. A fork's in-store `Copy` stays inside the store within
   the scope; a copy across scopes is read, opened, sealed and written.
4. **Whose key seals an upload** (its D6, decided 2026-12-26): the partition's key by default;
   a per-app setting, `uploads.seal_under`, seals an upload under the uploader's participant
   key instead. The consequences, as that brief states them: the participant's erase destroys
   the key and the file is unreadable everywhere it was copied, backups included; a read of it
   afterwards answers **"file removed"** (a typed result, `not_found.cipher_key` mapped by the
   attachment read, so the transcript keeps its reference and the agent is told the file is
   gone); the uploader's key must exist as long as anyone reads the file, and a replay or a
   fork after the erase reads "file removed" too. **What survives:** derived text. A conversion
   (§15.3), an extraction or an index entry made from the file is sealed under the partition's
   key, so it stays readable until the partition's key is destroyed, and the "file removed"
   message does not remove it. An app that must remove what the file said removes its derived
   text by its own erase.
5. **Names and descriptions** are content: the message's `attachments` list rides in the
   payload (sealed with it), a blob's `description` is sealed in place, and its `mime` and
   `bytes` are control and stay clear.

At erase, the partition's key destruction makes every attachment unreadable even where a delete
failed; the purge still deletes them (§7). The model provider sees plaintext, as it does the
user's text, which is the user's to know: the design says so in the app-facing document.
Telemetry: §11.

## 11. Telemetry

Spans, logs and metrics carry facts about attachments and never content: a count, a total size, the mime class (`image`, `pdf`, `text`, `other`), the root's declaration outcome, the estimated tokens and whether a part was degraded to a note. Not a filename (it is content: "Q3-layoffs.xlsx"), not a description, not a ref (a keyed digest of the file, §10: no oracle outside its scope, but still an identifier of the content), and not the text a scanner returned. A test greps a span, a log line, a metric label and an error envelope for a planted filename and a planted description, as the credential sources' test does. The activity view says "attached 2 files" by count, from the payload, with the names read by a participant who may read them, never composed by the node into a stored note.

## 12. Questions for the owner, answered 2026-12-26

- **Q1.** An actor that declares no `accepts` refuses attachments. **Decided (D12): yes, refuse
  everywhere; declare to accept** (§4).
- **Q2.** Rename `artifacts` to `attachments` in one change (§5.1). No ruling was asked; it
  stands as recommended.
- **Q3.** The default allow-list. **Decided (D12):** a node ceiling list (images, PDF, plain
  text, markdown, CSV, JSON; SVG and HTML off; office files not on it), a root declares within
  it, and the revision check refuses a declaration the app's model cannot take (§3, §4).
- **Q4.** Which attachments carry bytes. **Decided (D13):** the turn they arrive in, then an
  index entry the agent recalls with a tool; the same for large tool results (§6.2). The
  "last three messages" number is gone.
- **Q5.** No provider file ids in v1 (§6.4). No ruling was asked; it stands.
- **Q6.** `Offered` on the blob record and a store method (§8). No ruling was asked; it stands.
- **Q7.** The keyed ref and the key scope (§10). **Settled by the content-encryption brief**
  (D1, D2, D6); this design follows.
- **Q8.** Export and import carrying blobs (A7). No ruling was asked; it stands as
  recommended.

## 13. Build waves

Sizes: S under a day, M a few days, L a week or more. Each wave is a branch and a pull request; the tests named are what the wave needs beyond the usual contract and boundaries ones. The kernel's contract suites do not change except where A4 changes the artifact store.

- **A1 (M). The declaration and the typed reference.** `AgentDef.Accepts` and the SDK's `.accepts` (declaring none refuses, D12); `payload.attachments` replacing `payload.artifacts` end to end (usecase, loop, SDK, client, CLI, docs, recipe, handoff note); the post checks type, size, count against the declaration; the node's ceiling list (`attachments.types`, SVG and HTML off) and the upload's sniff; `attachments.session_bytes`. Tests: a table of refusals (no declaration, wrong type, a type outside the ceiling, a mismatched sniff, too big, too many, a ref not the caller's), the rename's grep test (no `payload.artifacts`), `TestEveryDestructiveCommandTakesYes` and the agent-surface tests for the renamed commands.
  **A1 built (2027-01-01).** What it left as the code has it: the stored type is the declared one (lower-cased, no parameters) once the sniff finds no contradiction, since a CSV, Markdown and plain text all sniff as `text/plain`; a root's declaration outside the ceiling list is refused at each post, not yet at the revision check (A3); `attachments.session_bytes` counts what participants and the caller uploaded, never an agent's or the platform's blobs; a reference's `mime` is a hint kept lower-cased, the blob's recorded type decides; the CLI's `send --attachment` takes `ref=name` and only `session attachment add` exists (no `get`/`list` yet); the blob routes keep their `/artifacts` paths; `arbor session attachment add` is on the recipe's ask list. The refusal codes are `req.invalid.attachments` (details `not_accepted`, `type`, `ceiling`, `max_bytes`, `max_count`), `req.invalid.attachment_type` and `limit.attachments`. The handoff note is `docs/console-handoff/2027-01-01-attachments-declaration-and-typed-reference.md`.
- **A2 (M to L). The model sees the file, for the turn.** `forModel` keeps parts; user items carry image and file parts; `resolveAttachments` replaces `inlineImages` (user items, `input_file`, text inlining, the fallback note) and applies the turn rule of §6.2: bytes on every call of the turn they arrive in, an index entry after it, for attachments and for large tool results (`attachments.result_threshold_bytes`); the `read` tool returns image and file parts (moved here from A5, since the index entries depend on it); the exchange records references (§5.5); the prompt-cache breakpoint after the turn's last attachment. Tests: per provider a request-mapping test (the scripted provider records the request) for image, PDF, text and an unsupported type on Chat Completions; the turn rule (second call of a turn carries the bytes, the next turn carries the index entry, and `read(ref)` brings them back); a large tool result stored once and indexed after the turn; **`TestAttachmentTurnBoundaryDropsBoundThinking`** (§6.2: the one refused request and the `drop_block` retry at the boundary, none after, the cache prefix byte-identical within the turn); a replay with the blob gone reads `unavailable`; the 1 MiB-image exchange test; determinism of the bytes across calls.
  **A2 built (2027-01-01).** What it left as the code has it, where it differs from the brief above:
  - **The turn rule** (`loop/attach.go`, `resolveAttachments`, pure over the journal and the store at each call): a user item's and a tool result's handles of the turn being run (`r.turnEpoch()`, a resumed turn's first step's epoch) become bytes on every call of the turn; an earlier turn's user handle is dropped (its index line, `[attachment NAME: MIME, N bytes, ref R, turn N]`, is in the text), an earlier turn's tool-result handle becomes a text line (`[image NAME: MIME, ref R, from an earlier turn: not sent again]`). The journal keeps handles (`domain.ImageRef{artifact, scope, mime, name, bytes}`), never bytes. The compaction request resolves with no bytes.
  - **Per type**: image to a data URL `input_image`; PDF to an `input_file` (data URL, filename); text, Markdown, CSV and JSON inlined as text under `[attachment NAME, MIME, N bytes]` up to `attachments.inline_bytes` (new, default 64 KiB, app scope, pinned on the session with the threshold), the rest noted `[the first X of N bytes; read {"ref":REF,"offset":X} brings the rest]`; any other type a `cannot read` note; a blob gone `[attachment NAME: unavailable, ref REF]`. A candidate whose API carries no files or images (`Capabilities.Files`/`Images`, which nothing read before) is sent a line saying so by the gateway (`model/gateway/uncarried.go`), not the bytes; Chat Completions' own refusal of a file part is unchanged.
  - **Large tool results**: the existing mechanism (`loop/memory.go`, the `tool_result` placeholder, the recall tool) already stored once and kept the whole result for its turn; A2 made its threshold a key, `attachments.result_threshold_bytes`. **Differs from the brief:** the default stays **4 KiB** (tests and the recall tool pin it; the brief's 32 KiB would change every existing result) and the scope is `app`, not `actor` (the loop reads the session's pinned parameters, not the live configuration, so an actor override has no path to it yet). `attachments.image_detail` is not built.
  - **Thinking boundary. Differs from the brief:** the brief expects one refused request and the provider's `drop_block` retry at the turn's boundary. The retry is per call and a stale bound block stays in the history, so every later call would be refused and retried. The loop instead leaves out an earlier epoch's Anthropic-bound reasoning that follows an item whose bytes became an index entry (`boundReasoning`), so the boundary costs no refused request; the provider's retry stays for what the loop cannot foresee. `TestAttachmentTurnBoundaryDropsBoundThinking` (a real Anthropic provider against a server that checks the binding) asserts: the turn's second call is byte-identical in its first message, the next turn's first request holds the index entry and no thinking block, the server refuses nothing and no request asks to drop. A turn that spans epochs by a resume is left to the fallback.
  - **Cache breakpoint**: an explicit one on the turn's last user-attachment part (not on a tool result; the Anthropic tool-result mapping has no `cache_control`). Anthropic's default marks (system end, newest message) are not added to a request that carries its own (`TestARequestsOwnBreakpointIsTheOnlyMark`), so such a request loses them: a follow-up.
  - **`read`** (`module/artifacts/tools.go`): an image or PDF blob returns `{parts: [input_text(metadata), input_image|input_file(handle)]}`, the bytes the model's for that turn by the same rule; a text blob is returned up to the same `attachments.inline_bytes` (the session's pinned value, else 64 KiB), the head with a note giving the size and the `offset` that reads on (`read` gained an `offset` argument, in bytes, for a blob), a tool-result screenshot (scope the coding module's home) is not recallable by `read`, which reads the session's blobs.
  - **The exchange** records the request in the reference form: a binary part is `{ref, mime, bytes, sha256}`, the context hash is over that form (`TestTheExchangeRecordsAReferenceNotTheBytes`, a 1 MiB image). `domain.Item.OutputImages` and `ToolResultParts` accept `input_file`.
  - **Follow-up (A5):** `read` recalls a tool-result image (a browser screenshot) from an earlier turn; it cannot now, since such an image's scope is the coding module's home and `read` reads session blobs only.
  - **Tests red first**: the loop tests, the gateway test, the tool-result file tests of `model/anthropic` and `model/responses`, and the updated A1 line test failed on `main` before the build (run against a clean checkout of `main` with the new test files); the request-mapping tests for a user item's image, PDF and text on the three providers passed on `main` already (the mappings existed) and pin them.
- **A2b (M). The plug points** (§15): `AttachmentScanner`, `AttachmentConverter` and the ranged read on `ArtifactStore` in `domain`, the `With…` options, in-memory and built-in defaults, the contract suites, the resolver calling the converter and the upload calling the scanner. Tests: each suite against the memory and the built-in implementation; a replaced scanner refusing an upload stores nothing; a converter's output is journaled as a derived blob and never re-run on replay; a failing converter degrades to the note; a store that fails reads `unavailable`.
  **A2b built (2027-01-01).** What it left as the code has it, where it differs from the brief above:
  - **The ranged read was already there** (content encryption C5): `ArtifactStore.GetRange(ctx, home, ref, off, n)` returns an `ArtifactRange` (the record, the bytes, the whole length), on the memory, local and S3 stores and the sealing decorator, with the `GetRange` group of `artifacttest`. A2b added no `ArtifactStore` method, so no store, chaos or fault case changed (the chaos decorator faults an artifact's writes only, as before); a converter's source reads through it (`AttachmentConvertSource.ReadRange`), and a store that fails a ranged read is `unavailable` to the converter and a note to the turn.
  - **The interfaces** (`domain/attachment_plug.go`): `AttachmentScanner{Name(); Scan(ctx, AttachmentCandidate) (AttachmentVerdict, error)}` with the candidate `{Name, Mime, Size, Reader, Source}` and the verdict `{Action: allow|refuse|replace, Reason, Replacement}`; `AttachmentConverter{Name(); Convert(ctx, AttachmentConvertSource, AttachmentConvertWant) ([]Part, error)}`, the source `{Ref, Mime, Name, Bytes, ReadRange}`, the want `{Kind: "text", MaxBytes}`; `AttachmentMatch func(mime) bool`, `AttachmentConverters` (the chain, `For(mime)`, `Names()`). Each has a `Name()` (the reflection needs one). `domain.ScanAttachment` runs a chain and `domain.RunAttachmentConverter` asks one converter and checks its answer (`ConvertedText`). Options: `arbor.WithAttachmentScanner(a, b, …)` (appends, in order) and `arbor.WithAttachmentConverter(match, c)` (appends; the embedder's are asked before the text inliner that ships).
  - **Built-ins.** The scanner that ships is `domain.AllowAllScanner` and a node with no scanner runs none (§15.2: the sniff is validation, not a scanner). The converter that ships is `domain.TextInliner` (UTF-8 text up to the bound, read by ranged reads of at most the bound and a byte), matching `text/*`, JSON, XML, YAML and the text formats the loop does not read itself (NDJSON, TOML, JavaScript, SQL, shell). **No image, PDF, office or OCR library ships.** In practice the default chain converts only what an operator added to `attachments.types` (NDJSON, TOML, a script); the loop reads `text/*`, JSON, XML and YAML itself, as in A2, and asks no converter for those, for an image or for a PDF.
  - **Contract suites** (`domain/scannertest`, `domain/convertertest`, each with its in-memory implementation and failure modes: down, one call failing, a done context): each runs against its in-memory implementation and the built-in (`domain/*test` tests), and the scanner suite again through the node's own upload (`usecase`).
  - **The scanner is called by the upload** (`usecase.Blobs.Put`): after the sniff, the ceiling list and the session's total (so an upload those refuse is never scanned), once, with the bytes and the sniffed type. **Differs from the brief:** an upload route carries no filename, so `Candidate.Name` is empty for an upload (it is the message's reference that names a file); only `upload` is a `Source` so far (A6 adds the others). A replacement is sniffed and counted against the session's total again before it is stored, and its ref is the replaced bytes'. A scanner error is `unavailable.attachment_scanner` (retryable) and fails closed; `attachments.scan_fail: open` skips a scanner that failed or answered no verdict and stores the file. `req.invalid.attachment_refused` carries the scanner's reason and its name; a refusal stops the chain.
  - **The converter is called in `consume`** (`loop/convert.go`, from `withAttachments`), as the note in §15.3 says: for an attachment of a type the loop does not carry itself (neither an image, a PDF nor a text type) for which the chain has a converter. The text is put as a `text/plain` derived blob of the session (created by the agent's own id; the record's description names the source, since `domain.Artifact` has no source field and adding one would change three stores' schemas; a blob the session already held under that content keeps its record), and the user item holds a handle to it (`domain.ImageRef` gained `Text`, so a derived blob that dedupes with its own source, which a converter that changes nothing produces, is still read as text; `read` now shows the same text formats as text). The index line ends `, as text: ref <derived>, turn N]`. The store seals it as any session content, under the partition's key, even where the source is under the uploader's (`uploads.seal_under`); a test destroys the uploader's key and reads the derived text on. A replay and a fork read the journaled item: the tests count the converter's calls across two model calls, the next turn, a resumed turn and a fork (one).
  - **The step's note** is the loop kind `attachments.converted` and so the note type **`loop.attachments.converted`** (every loop note carries the `loop.` prefix; **differs from the brief's `attachments.converted`**): `{source, want, derived, converter}`, sealed whole as any loop note not named a control note. It is never read back.
  - **Bounds.** `attachments.convert_bytes` (default 1 MiB, pinned on the session) bounds what a conversion may total: the converter is told it (`Want.MaxBytes`) and the node refuses a result over it (`limit.attachment_convert`) whatever the converter says; the source's size is not bounded (an upload already is). `attachments.convert_timeout` (default 30 s, pinned) is the deadline, on the engine's call timers (so a test fires it), cancelling the converter's context. `attachments.scan_fail` is read live at each upload. **Differs from the brief:** `Want` carries no provider `Capabilities` (A2b asks for text only, and the loop does not know the candidate at consume; A3 adds them when the revision check reads them), and a converter's answer is text only (an image result, the resize, is A3).
  - **Failure.** A converter that fails, times out, answers nothing or too much, a store that fails the ranged read or the put: the attachment is the note it was (`cannot read this type`), the index line says `could not be converted to text`, the audit records `attachment.convert_failed` with the converter's name and the error's code (never its words) and the turn goes on; the converter is not asked again on a later call of the turn.
  - **Reflection.** `NodeReflection.Attachments` `{scanners, converters}` names what runs.
  - **Tests red first**: the domain suites and settings, the upload's, the loop's conversion tests and the `read` test failed on the stubs or the unchanged code before each piece was built (domain and settings against stub functions, usecase and loop against the unchanged behavior, artifacts against the reverted `textual`); the root tests (options, reflection, telemetry) were written before the options existed and did not compile until they did, and were not run red. The handoff note is `docs/console-handoff/2027-01-01-attachments-plug-points.md`.

- **Built (A5), 2027-01-01: tools.** `ws_import`, `ws_export`, a screenshot as a blob, and MCP images as blobs. Where this differs from the brief above:
  - **The screenshot is a blob of the session, not of the coding module's home.** `ws_browser_screenshot` puts the image in the session's own home (`m.d.Blobs.Put(session, …)`), so `read(ref)` reaches it on any later turn with no change to `read`, and the session's purge takes it. The image handle's `scope` is now the session id (was `coding~<app>[~p~<partition>]~outputs`); the module's home keeps the engines' kept outputs only. `TestAScreenshotIsAnImagePart` was changed for it (it asserted the old scope). A fork's `read` cannot reach a blob of its origin session, for a screenshot as for an attachment (the fork copies the documents its steps name, not every blob).
  - **`ws_import {ref, path}`** copies the session blob `ref` to `path` of the workspace's tree and answers `{path, ref, mime, bytes, text}`; its fact is `coding.import {path, ref, mime, bytes, created}`. It makes a file: a path that holds a file (or a directory) is refused (`conflict.exists`), never overwritten, the same on a host. The bytes are read by the module inside the call and ride beside it, never in the args, the reply or the ledger. **`ws_export {path, name?, mime?}`** makes the file a blob of the session and answers `{path, ref, name, mime, bytes, text}` (fact `coding.export {path, ref, name, mime, bytes}`), the type from `mime`, else an image or PDF by its bytes, else its extension, else a sniff; the same bytes are the same blob. Both are offered only on a node that keeps blobs (`Deps.Blobs`), and are workspace-actor operations (`import`, `export` after `push` in `coding.Operations()` and the SDK's `workspaceOperations`; `coding.import` and `coding.export` in `workspaceSummary`).
  - **On a workspace of this node** the engine's own `files.Tree` does the work: `Tree.Resolve` (the path rules: no `..`, no absolute path, no symbolic link out of the tree, the protected and hidden lists, the bare-repository shape), and for an import `Tree.Write` (quota, the change lock, the receipt that answers a repeat of the call id). An export opens the resolved file and checks it is the regular file the rules named. Cap: 15 MiB (`coding.MaxTransferBytes`) each way, checked from the blob's or file's size before a byte is read; `req.too_large.transfer`. **A limit of the engine's write:** it refuses content with a line that is only `...` (a placeholder) or a first line starting `gitdir:`, so a file with one cannot be imported there; the refusal says so.
  - **On a workspace on a host, workspace/1 has no tool that writes or reads bytes.** Its contract names `upload` and `download`, and the contract marks them unbuilt (they wait on a link maker an embedder supplies); no daemon of the Workspace version the node links (v0.14.4) lists either. So the translation (`module/coding/remote/ops_transfer.go`, the table's `import` and `export`) uses what exists: an import is the daemon's `write` of the file as text, `version: absent` so it only makes a file, for a file of valid UTF-8 with no NUL up to the write's 64 KiB (`remote.WriteBytes`); an image or any other binary file, and a text file over 64 KiB, is refused before anything is sent (`unavailable.workspace_remote.binary`, `req.too_large.transfer`), naming the tool the daemon lacks. An export is the daemon's `read` page after page, the numbers taken off, the lines joined back, and **the bytes handed over only if they hash to the version the daemon names** (the SHA-256's first 12 hexadecimal characters of the whole file): a long line the read cut, an ending it dropped or a change between pages is refused (`unavailable.workspace_remote.inexact`), a binary file too; a file past 256 KiB (`remote.ExportBytes`) is refused. The honest gap: a photo cannot go into a workspace on a host, or a generated image come out of one, until a daemon builds `upload` and `download`; the fix is in `github.com/loaapp/workspace`, not here. `Request.Blob` and `Request.Take` carry the bytes beside the call; the table's `import` is a changing call with the write's receipt dedupe.
  - **MCP image content is stored and returned as an image part** (`tools/mcp`, `Options.Blobs`, `Options.MaxImageBytes`, default 5 MiB): an MCP tool result's image content becomes a blob of the calling session (`created_by` `mcp:<server>`), and the result `{parts: [input_text…, input_image{artifact, scope, mime, bytes}]}` (structured content as a text part). An image over the cap, of a type a model does not take (not PNG, JPEG, GIF, WebP) or a blob store that failed is described in the text, not kept, and the call is answered. With no blob store the result is as it was.
  - **`read` on an agent:** the tool exists for an agent that declares `.artifacts([...])` (or docs); an agent that only `.accepts(…)` has no `read`, as before (the wave's tests declare a kind). Recorded here because the recall of §6.2 depends on it.
  - **Tests, and which were red first.** Red first (failed to compile or failed before the code): `TestAScreenshotIsAnImagePart` (the scope), the `tools/mcp` image tests (unknown `Options` fields), the remote translation's tests (`remote/transfer_test.go`: the ref round trip byte for byte on the stand-in daemon, the cap of 64 KiB exactly and one over, the binary refusal, no overwrite, `..`/absolute/symbolic link refused for both, the inexact export, a file of several pages) and the local ones (`module/coding/transfer_test.go`: the round trip, the path rules, the caps, the repeat, the tools offered only where blobs are), all failing to compile before `OpImport`, `MaxTransferBytes` and the rest existed. Written with the code and green the first time they ran (not seen red): the agent test on a host (`remote_transfer_test.go`) and the owner's case (`coding_attachments_test.go`: a design attached to a turn, `ws_import`, a browser screenshot on a stand-in runtime, and on the next turn `read` of both refs puts both pictures, byte for byte, in one model request). The two table tests that list every operation were updated for the new ones.
- **A5 (M). Tools.** `read` recalls a tool-result image (a browser screenshot) from an earlier turn; `ws_import` and `ws_export` on a local and a remote workspace (the daemon test stand-in); MCP image content stored and returned (the `read` tool's parts moved to A2). Built straight after A2b (the owner, 2026-12-28: an image sent on a chat turn reaches the workspace). Tests: a ref round trip through a workspace; an agent that recalls an attached image and a browser screenshot in one turn and is sent both; the path rules; a cap on a remote write.
- **A3 (S). The revision check and capabilities.** `CheckRevision` refuses a declaration the app's model cannot take, reading `Accepts` against `Capabilities.Images/Files`, a converter's coverage and the ceiling list (D12); `MaxImageBytes/MaxFileBytes` on the capabilities and the degrade rule. Tests: a refusal per combination; an oversize image degrades to a note.
  **A3 built (2027-01-01).** What it left as the code has it, where it differs from the brief above:
  - **The check** is `catalog.AttachmentDetails(manifest, settings, node)`, run by `catalog.CheckRevision` through the option `catalog.WithAttachments(node)` (its signature gained a variadic option, so no caller changed) and by the use cases' `checkRevision`, which the strict publish of a revision, the draft's review, publish and patch and the release reads all call. Where a deploy now fails: the operator's strict publish of a revision (`PublishRevision` with `Strict`) and the draft's publish; a one-shot publish, a boot and `PutAppSettings` never block on it (they record what is missing as warnings, and this is not one of them). The refusal is the check's one code, `req.invalid.settings` (`domain.CodeInvalidSettings`), with one detail per declared type: field `agents.<agent>.accepts.types[<i>]`, code `ceiling` (`domain.DetailCeiling`: nothing of the type or family on the node's `attachments.types` of the settings checked) or `model_cannot_take` (new, `domain.DetailModelCannotTake`), the message naming the agent, the declared type, the candidate's model and API and the concrete types left. **Differs from the brief:** no new code, and no finding per candidate: the first candidate of the agent's policy (its model, then its fallbacks, as `ModelConfig.Policy` flattens them) that cannot take a type is the one named.
  - **What is checked.** A declared type or family is expanded to the image types (PNG, JPEG, GIF, WebP) and PDF it covers inside the ceiling; each needs `Capabilities.Images` (images) or `Capabilities.Files` (PDF) of every candidate, or a converter of the node's chain whose match takes it (`arbor.WithAttachmentConverter`, the text inliner that ships). A text type is inlined for every model and any other type on the ceiling is a note, so neither is refused by a model. A candidate whose API the node does not know, that names none (it would run on the node's base model, which the check cannot see, as `ReasoningWarnings` cannot) or an agent on no model is not checked. The settings' provider records are resolved first (they carry the API). The node's knowledge is `catalog.AttachmentNode{API, Converts}`, built by the root from `providers.Registry.Capabilities(api)` (a provider built for a placeholder endpoint, asked its capabilities) and the converter chain.
  - **A known gap, for the next wave.** The loop asks a converter only for a type it does not carry itself (`needsConversion`: not an image, not a PDF, not a text type) and does not know the candidate at consume, so a converter plugged for `image/*` or `application/pdf` makes the check pass while a turn on a model that cannot carry the type still gets the gateway's note, not the converter's text. Converting an image or PDF for a candidate that cannot carry it (and the image resize of §15.3) belongs where the candidate is known, the gateway's attempt; it is not built. `Want` still carries no `Capabilities`.
  - **Limits and the degrade rule.** `model.Capabilities` gained `MaxImageBytes` and `MaxFileBytes` (bytes of the file; 0 unknown, nothing degraded). The gateway's `withoutUncarried` applies them per candidate, in a user message and in a tool result: a data-URL image or file whose decoded size is over the candidate's limit becomes a text part `[image (image/png, 6000000 bytes) was not sent: over this model's limit of 5000000 bytes per image]`, and the request goes on; a fallback with a larger limit is sent the part whole. A part that is not a data URL (a URL, a file id) has no size to measure and is sent. **Differs from the brief:** it is the gateway, not the resolver, since only the gateway knows the candidate; and there is no per-endpoint override yet (the values are the provider's).
  - **Limits as filled** (public documentation, read 2027-01-01): Anthropic `MaxImageBytes` 7,500,000 (the vision guide's "10 MB (base64-encoded) on the Claude API", 5 MB on Bedrock, which this provider reaches only through an endpoint of its own; 10,000,000 characters of base64 are 7,500,000 bytes), `MaxFileBytes` unknown (the PDF guide states a 128 MB request and 100 or 600 pages, no size per file); Responses `MaxFileBytes` 50,000,000 (file inputs: "each file must be under 50 MB", 50 MB a request), `MaxImageBytes` unknown (the images guide states 512 MB a request and 1,500 images, no size per image); Chat Completions carries no file and states no image size, both unknown.
  - **Tests red first.** The catalog's refusal table, the ceiling test and the `CheckRevision` test failed against a stub returning nothing; the gateway's two degrade tests failed on the unchanged code; the anthropic and responses limit tests failed before the fill (the chat one passed, pinning zero). The root test `TestTheOperatorsPublishRefusesADeclarationTheModelCannotTake` was written after the wiring and shown failing only by removing the wiring for a run; the registry's capabilities test was written with the code. Two existing tests that pinned a whole `Capabilities` value (anthropic, responses) were changed for the new fields.
- **A4 (M). Offer and download.** `ArtifactStore.Offer`, the three stores, the contract suite, the chaos decorator; `ReadsBlob` admits an offered blob; the download headers (§7); `ctx.attach`; an outbox entry's `attachments`. Tests: an offered blob is readable by a participant and an unoffered agent blob is not; headers on an SVG; a fork copies the flag.
- **A6 (M). A2A and the outbound webhook.** FilePart in, raw adopted, url refused unless `fetch_urls`; FilePart out; the card's input modes; the entry's `attachments`. Tests: a conformance walk of the reference A2A client with a file; a url part through the egress guard (a private address refused, a redirect to one refused, a stream over the cap stopped).
- **A7 (S to M). Lifecycle.** Participant erase removes the blobs the participant made; export and import carry blobs (Q8); a purge and an archive count. (The scanner's wiring moved to A2b below.) Tests: erase and purge leave no blob (`usecase/check.go`'s residue check names a blob no row references); an import with a missing blob.
- **A8 (L, only when asked). Large content and the file-id cache.** The upload target and landing place (§3), signed URLs for the webhook, the file-id cache (§6.4), the orphan sweep. Not scheduled.
- **The encryption waves** are the P1 program's, not this one's: §10 defers to the content-encryption brief (C5 for the chunked blobs, the `uploads.seal_under` setting and the "file removed" read; C6 for the keyed refs and the `Digester`). A2 and A4 do not wait for them: the store they call is the same interface.

The console's composer and display (§9.4) are `ui`'s work, started after A1's handoff note and finished against A2.

## 14. What is left out

Extraction (OCR, PDF text, audio transcription, video) is a converter or an app's tool, never built in. Shipping an image library, an office parser or an OCR engine in the node is out: those are the converter's (§15.3), brought by the embedder; the built-in default converts nothing. EXIF stripping is the client's duty by default, because a photo's location is the user's to withhold, and a converter may do it. Malware scanning ships as a hook, no scanner. Audio and video attachments: the `audio` part type exists in the item model and no provider mapping uses it; add when a provider route does. Multipart upload and resumable upload (A8). A per-participant quota (only the session's). Editing or replacing an attachment after a send (a new message). A shared library of files across sessions: that is the artifacts module, and an attachment becomes one by an actor's `write` of its content, not by the platform.

## 15. The pluggable pieces (owner, 2026-12-26)

Owner's requirement: every piece an embedder may want to replace (their own encryption, search, scanner) sits behind an interface. Each piece below has the shape of `WithAuthenticator`: an interface in `domain` defined by its consumer, a `With…` option on the composition root (`arbor.WithAttachmentScanner` and the like; an unset option is the built-in default), an in-memory implementation that models its failures, a contract suite (`domain/<name>test`) run against the in-memory, the built-in and any real implementation, and a default that works with no configuration. A replaced piece is named in the node's reflection so an operator sees what runs. The decision is one section so the three are read together.

### 15.1 Where the bytes are: `ArtifactStore` suffices

**Recommendation: no dedicated attachment store.** `domain.ArtifactStore` already is the seam: Put/Get/Stat/List/Delete/Copy/DeleteSession, a memory, local and S3 implementation, a contract suite (`artifacttest`) and fault models, and an option swaps it. Attachments are blobs, so a bring-your-own store (GCS, Azure, a customer's vault) implements that interface and passes `artifacttest`. A second interface would duplicate the first and fork the lifecycle (purge, archive, fork copy, erase), which is all written against it. Two extensions, both on the existing interface and its suite: `Offer` (§8), and a **ranged read**, `GetRange(ctx, home, ref, off, n)`, so a converter or the chunked cipher (§10) need not buffer 15 MiB; the memory and local stores implement it trivially, S3 with a range request. Bring-your-own **encryption** is the same: the content-encryption brief makes the key source and the cipher pluggable (`arbor.WithContentKeySource`, `arbor.WithContentCipher`), so a customer's KMS or HSM plugs in there and attachments inherit it; this design adds no second one.

### 15.2 The scanner: `domain.AttachmentScanner`

`Scan(ctx, Candidate) (Verdict, error)` where `Candidate` is `{Name, Mime, Size, Reader, Source}` (`Source` is upload, a2a_raw or fetched_url) and `Verdict` is allow, refuse with a reason (`req.invalid.attachment_refused`), or **replace** with sanitised bytes (the owner's "scanner or sanitiser": a DLP redaction, an SVG scrub, an EXIF strip, a macro strip). Several scanners chain with `arbor.WithAttachmentScanner(a, b, …)` in order, each seeing the previous one's output. It runs before `Put` (upload) and before adoption (a2a raw, a fetched URL), so a refused or unsanitised byte never reaches the store; the stored blob is the replaced bytes and its ref is theirs. A scanner error is `unavailable` and fails closed by default (`attachments.scan_fail: closed|open`, tagged `app`). It is handed a reader and a size, not the whole body, so an out-of-process scanner (ClamAV over a socket, a DLP service over HTTP) streams; the embedder reaches the network through the egress guard where they use ours. Built-in default: none (nothing scans); the type sniff of §3 is validation the upload always does, not a scanner. Contract suite: a scanner is called once per candidate, a refusal stores nothing, a replacement's bytes are what is stored and referenced, an error follows `scan_fail`, a chain applies in order.

### 15.3 The converter: `domain.AttachmentConverter`

For a type a provider cannot take (a PDF on Chat Completions, an office file, an image above the provider's limit, audio) the resolver (§6.1) asks the converter instead of degrading to the note. `Convert(ctx, Source, Want) ([]Part, error)`: `Source` is the blob (ref, mime, a ranged reader), `Want` is what the model can take (`text`, `image/jpeg`, a size bound, the provider's `Capabilities`), and the result is parts (text, or a smaller image). It also serves resizing (an image over `MaxImageBytes`) and PDF-to-page-images. Chained and selected by type: `arbor.WithAttachmentConverter(match, c)`, the first whose `match` fits wins.

**The conversion is committed, not recomputed (decided, owner D14, 2026-12-26).** The converter's output is put in the blob store as a derived blob (created by the platform, its record naming the source ref) and the user item holds the derived ref; a replay and a fork read the same bytes and never run the converter again, a nondeterministic converter (an OCR model) cannot change history, and the cost is paid once, when the message is consumed. The conversion is a recorded call of that step (a call's result is one of the five things a step commits), so a crash resumes with the converted bytes and does not convert twice. Under encryption the derived blob is sealed under the partition's key even where the original is under the uploader's (§10), so it survives the original's removal. **Checked before A2b (the conductor, per D14, 2027-01-01): a recorded call is not the mechanism.** Recorded calls are the script host's (`script/hostcall.go`: `HostCalls.Site` and `Record`, reused only on the resume of an unfinished turn) and the loop's own model and tool results (`loop/journal.go`); the loop's `consume` (`loop/loop.go`, `withArtifactRefs` in `loop/window.go`) builds the user item before any checkpoint and has no seam for one. So the conversion runs in `consume`, the derived blob is put, and the user item holds the derived ref: the journaled item is what a replay and a fork read, so they never convert again. The step's note (`attachments.converted`: the source ref, the want, the derived ref) records the fact for audit and is never read back to skip work. A crash before that step commits converts again (at least once, never twice in history); the converter contract says so. A converter failure is the note, never a parked turn. Size and time are bounded by the node (`attachments.convert_bytes`, a deadline). Built-in default: the text inliner of §6.1 alone; no PDF, office, OCR or image library ships. Contract suite: a converter is asked once per (ref, want); its result is journaled by reference; a replay does not call it; a failure degrades to the note; a result over the bound is refused.

### 15.4 Search is the same shape, not this design's

A bring-your-own search backend belongs to the embeddings and search design and follows the same rules (a `domain` interface, a `With…` option, an in-memory index, a contract suite). For attachments the hook is that a converted text part is the text such an index would take, and a deletion (purge, erase) must reach the index through the module lifecycle face: an index holding an attachment's text is erased with it.

### 15.5 Rules for every plug point

- The interface is defined by its consumer and takes no context carrier; a capability is a parameter (CLAUDE.md).
- No default does network I/O; no default fails to start the node.
- Each With… option appears in the node's reflection with its implementation's name, and an implementation sets no span attribute carrying content (§11); a contract test checks it.
- A replaced piece is a deployment decision, never a per-app one, except `accepts` (§4), which stays the app's.
