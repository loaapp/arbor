# 2027-01-01: the attachment plug points: a scanner, a converter, and what the node says runs (`docs/2026-12-26-design-attachments.md`, wave A2b)

Three changes the console can show; no route changed and nothing is removed.

| Where | Old | New |
|---|---|---|
| an upload's refusals (`POST /v1/apps/{app}/sessions/{id}/artifacts`) | `req.invalid.attachment_type`, `limit.attachments`, the params and auth codes | also `req.invalid.attachment_refused` (400: a scanner the deployment plugs in refused the file; `reason` is the scanner's own words, detail `scanner` its name) and `unavailable.attachment_scanner` (503, retryable: a scanner could not answer and `attachments.scan_fail` is `closed`, the default). A refused upload stores nothing |
| a user message's index line for a file the model cannot read itself (an office file, an archive) and for which the node runs a converter | `[attachment <name>: <mime>, <N> bytes, ref <ref>, turn <T>]` and a "cannot read" note | the same line with `, as text: ref <derived>` before `, turn <T>]` when the converter produced text (the user item then holds the derived blob's ref: a `text/plain` blob of the session, created by the agent that read the message, its description `converted from <ref>`), or `, could not be converted to text` before `, turn <T>]` when it failed (the note stays). A handle part of such an item may carry `"text": true` |
| the step of a turn that converted | — | a loop note `loop.attachments.converted` on the step: `{source, want: "text", derived, converter}` (refs and names only) |
| the node's reflection (`GET /v1/admin/nodes`, `NodeReflection`) | — | `attachments: {scanners?: [name…], converters: [name…]}` in the order they run; no scanner is the default; the converters end with `builtin:text` |
| the settings schema | — | `attachments.scan_fail` (`closed` or `open`, default `closed`), `attachments.convert_bytes` (default 1048576: the most text a conversion may total) and `attachments.convert_timeout` (default `30s`), all app scope; the last two are pinned when a session opens |
