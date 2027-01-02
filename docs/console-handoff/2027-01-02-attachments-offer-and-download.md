# 2027-01-02: an actor's offered file and the download headers (`docs/2026-12-26-design-attachments.md`, wave A4)

What the console can show and must follow; no route is removed or renamed.

| Where | Old | New |
|---|---|---|
| an outbox entry's body (any type, `reply` the usual) | only what the actor put in it | may carry `attachments: [{ref, name, mime, bytes}]` beside its own fields: files the actor offered to the session's participants (`ctx.attach`, then `ctx.emit(type, body, { attachments })`). `name` is the file's name (no path), `mime` and `bytes` are the store's record. Render each as a chip with a download link |
| `GET /v1/apps/{app}/sessions/{id}/artifacts/{ref}` for a blob an agent made | refused to a participant (403) unless a participant's subject made it | allowed to whoever may read the session **when the blob was offered** (`Artifact.Offered`, set by `ArtifactStore.Offer`); an agent's blob no one offered is refused as before. An operator reads every blob as before |
| the download's response headers | `Content-Type` (the stored type), `Content-Length`, `Cache-Control` | also `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox` on every download, and `Content-Disposition`: `inline` for `image/png`, `image/jpeg`, `image/gif` and `image/webp`, `attachment` for every other type (SVG, HTML, PDF, text, JSON, CSV, …). A PDF or text file is therefore a download, never shown in the node's origin; render a type in place from the fetched bytes yourself if you want it |
| the same route, a new optional query `?name=<filename>` | — | the filename in `Content-Disposition` (`attachment; filename=report.csv`); cleaned to its last path element with control characters removed. Without it the disposition names no file. Pass the entry's (or the message's) `name` |
| a forked session | — | a blob the origin offered is offered in the fork (the flag travels with the copy) |
| an agent's `reply` entry after the model called the new `attach` tool | only its text (or typed value) | carries `attachments: [{ref, name, mime, bytes}]` for every file the model offered since its last reply (a file offered and not yet answered rides the next reply). Fetch each with `GET …/artifacts/{ref}?name=<the entry's name>`: the blob record holds no filename, so **pass the outbox entry's `name` as `?name=`** or the download names no file |
