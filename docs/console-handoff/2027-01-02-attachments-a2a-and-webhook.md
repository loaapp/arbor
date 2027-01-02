# 2027-01-02: files over A2A and the outbound webhook (`docs/2026-12-26-design-attachments.md`, wave A6)

What the console can show and must follow; no route is removed or renamed.

| Where | Old | New |
|---|---|---|
| an A2A agent's card, `defaultInputModes` | `text/plain` | `text/plain` followed by the task root's declared `accepts.types` (a family such as `image/*` stays a family). Show them as what the agent takes |
| A2A `SendMessage` and `SendStreamingMessage`, a `raw` part | `ContentTypeNotSupportedError` | adopted as an attachment of the session (the upload's checks and the scanners); the caller needs `session.upload`; a refused file is `InvalidParams`, nothing stored |
| the same, a `url` part | `ContentTypeNotSupportedError` | still refused unless the environment's new setting `attachments.fetch_urls` is on; then fetched over https through the egress guard. The settings form lists it (scope `env`, off by default, not settable in an app's defaults) |
| an A2A artifact or a reply | text and data parts | also file parts: `raw` up to 256 KiB, else a `url` to `GET /v1/apps/{app}/sessions/{id}/artifacts/{ref}?name=` that the client's own token downloads; a push notification carries the url only |
| the outbound webhook's `entry` | `kind`, `payload`, ... | also `attachments: [{ref, name, mime, bytes, sha256}]` when the payload names files (by reference, never bytes; no download URL yet: signed URLs are wave A8) |
| the SDK, a task's artifacts | text, data, `{kind, content}` | also `{ attachments: [...], name? }` (what `ctx.attach` returned); the record's artifact gains `files` |
