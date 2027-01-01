# 2027-01-01: the model sees the file for the turn; the exchange holds references (`docs/2026-12-26-design-attachments.md`, wave A2)

A file attached to a message is now sent to the model: its bytes ride every call of the turn it arrives in, and an index entry stands in for them from the next turn (the `read` tool brings them back). What the console reads changes in three places.

| Where | Old | New |
|---|---|---|
| the attachment's index line in the model's view of a message (the step's request, the exchange) | `[attachment <name>: <mime>, <size> bytes, ref <ref>, "<description>"]` | the same, ending `, turn <N>]` where N is the turn (epoch) the file arrived in |
| a user item in a recorded request (`exchange` of a model call) | text parts only | the message text with its index lines, then for each attachment of the turn a part: an image as `{type: input_image, …}`, a PDF as `input_file`, a text file as `input_text` headed `[attachment <name>, <mime>, <N> bytes]`. A binary part is recorded in its **reference form**, `{ref, mime, bytes, sha256}`, never as base64 (`arbor` keeps no second copy of a photo in each exchange); show it as a chip or a thumbnail by `ref` through the existing blob route |
| the `read` tool's result for an image or a PDF | a description (`bytes`, `mime`, no content) | `{parts: [input_text (metadata), input_image or input_file (a handle)]}`; a tool result part of type `input_file` is new |
| the settings schema | — | `attachments.inline_bytes` (app scope, default 65536: the most of a text attachment sent inline) and `attachments.result_threshold_bytes` (app scope, default 4096: a tool result larger than this is kept and indexed after its turn) |

Nothing is removed and no route changed.
