# 2026-12-29: recrypt (`/v1/admin/recrypt`), content encryption wave C10

Three new operator routes, three new error codes. Nothing is renamed or removed.

| Route / command | Scope | What it does |
|---|---|---|
| `POST /v1/admin/recrypt` (`arbor admin recrypt run`; `replace-digest-key` is the same call with `replace_digest_key`, behind `--yes`) | `admin:write` | one bounded call of a scope's recrypt job. Body `{app, partition?, rotate?, replace_digest_key?, budget?}` (`rotate` and `replace_digest_key` only when the call starts a job). A scope is an app, or one of its partitions |
| `GET /v1/admin/recrypt?app=&partition=` (`arbor admin recrypt status`) | `admin:read` | the scope's unfinished job, if any, and what the scope holds at rest: sealed values by data key version, blobs by digest key generation. It reads the scope's content to count it, so it is as slow as a walk of it |
| `POST /v1/admin/recrypt/retire` (`arbor admin recrypt retire`) | `admin:write` | destroys a data key version (`version`) or a digest key generation (`digest`) that nothing at rest names. Body `{app, partition?, version?, digest?}`; answers 204 |

`run` answers `{scope, plan: {version, digest, replaced?}, phase, done, until?, read, changed, swept, totals}`: `phase` is `settle`, `convert`, `verify`, `sweep` or `done`; `until` is set while the job waits for the other nodes' key caches (a minute by default after a rotation or a replaced digest key: call again then); `totals` is the job's counts by plane (`kernel`, `blobs`, `memory`, `artifacts`, `quality`, `coding`, `outbound`, `schedules`). `status` answers `{scope, keys: {version, digest}, job?, held: {versions: {n: count}, digests: {n: count}, unreadable}}`.

Errors: `409 conflict.recrypt_running` (retryable: another call holds the scope's lease, or a job is unfinished and the call asked for a rotation: show "a recrypt of this scope is running"), `409 conflict.recrypt_in_use` (a retirement while a value or blob still names the key; the current version and generation always), `503 unavailable.recrypt_store` (the node does not seal its content, keeps its rows in memory, or its blob store or key source cannot do it).

A replaced digest key renames every blob and ref of the scope: the console should confirm it as it confirms an erase. No key material is ever in an answer.

No old name changed, so there is no table of renames. A console that ignores the new routes loses nothing it showed before.
