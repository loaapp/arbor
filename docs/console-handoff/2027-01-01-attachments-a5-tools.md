# 2027-01-01: the workspace imports and exports files, a screenshot is a file of the session, an MCP image is a blob (`docs/2026-12-26-design-attachments.md`, wave A5)

No route changed. Four shapes the console can show.

| Where | Old | New |
|---|---|---|
| a `ws_browser_screenshot` result's image handle (`{artifact, scope, mime, bytes}`, and the `coding.browser` fact's `screenshot`) | `scope` was the coding module's home (`coding~<app>[~p~<partition>]~outputs`) | `scope` is the session id: the screenshot is a blob of the session, read from the session's artifacts like an attachment |
| the workspace actor's operations and tools | read … push | also `import` and `export` (`ws_import {ref, path}`, `ws_export {path, name?, mime?}`), offered where the node keeps blobs. A held call and a reply as any other `ws_` call |
| the workspace's facts | — | `coding.import {path, ref, mime, bytes, created}` (the activity line reads `imported <path>`) and `coding.export {path, ref, name, mime, bytes}` (`exported <path>`) |
| a tool result from an MCP tool that returned an image (`tools/mcp`) | the image content only described in the result JSON | `{parts: [input_text…, input_image {artifact, scope: session, mime, bytes}]}`; an image over 5 MiB or of a type a model does not take is described in the text and kept nowhere |

On a workspace on a host an import takes text up to 64 KiB and an export gives text up to 256 KiB (workspace/1 has no tool that carries bytes); the refusals are `unavailable.workspace_remote.binary`, `unavailable.workspace_remote.inexact` and `req.too_large.transfer`.
