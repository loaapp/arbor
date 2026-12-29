# 2026-12-29: a node that stores content in clear says so on its warnings

A node reports a warning with the code `content_in_clear` on `GET /v1/admin/nodes` and the operator's `/healthz` (the `warnings` list the Overview already reads for `dev_secret` and `coding_sandbox_none`) when it has no key to seal content with, or an operator turned encryption off (`--content-encryption off --allow-clear-content`). A `--dev` node reports none.

| Where | New |
|---|---|
| node reflection `warnings[]` | `{code: "content_in_clear", reason, since}` |
| the Overview's node health strip | show it as a standing error-level notice: the node's stores and backups hold what users, models and tools say in plain text |

Nothing else changes in a served shape. A sealed identity's `name` and `attributes` read as before (the directory opens them); a session whose scope key is destroyed shows in the consistency check as `check: "content"`, `what: "content.unreadable"` (a new `check` value for the checks list's filter and its labels).
