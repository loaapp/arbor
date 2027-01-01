# 2026-12-31: a node's reflection says its schema release, and `/healthz` says when it drains (`docs/2026-12-29-design-migrations.md` §6, wave M6)

New served shapes, nothing renamed or removed.

| Where | Old | New |
|---|---|---|
| a node's reflection (`GET /v1/admin/nodes`, the fleet hash) | no schema member | `schema`: `{release, stores: [{store, found, wanted, ahead?, floor?, contract_pending?}], draining?, refusal?, reason?}`; `release` is the schema release of the binary (`v1.2.0`, or `unreleased`), `stores` what it found in the database's `arbor_migration` at its last check, `draining` true once the database's floor rose above it (`refusal` the code, `conflict.schema_ahead`, and `reason` the words naming the release to run). Absent on a node with no database of its own to ask (in process). |
| `GET /healthz` on a draining node | `200 ok` | `409` with the error envelope `{code: "conflict.schema_ahead", reason, details, retryable: false, traceId}`; a node taking work answers as before |
| `arbor admin migrate --json` (`--plan`, and a run) | plan steps `{version, name, kind, sql, …}`, report `{applied, stores, backup}` | each plan step also carries `release`, `floor` and `deferred` (a contract step left for `--contract`), the report a `deferred` list of `{store, version, name, kind}` |

The console's node list may show a "draining" mark where `schema.draining` is true and the release beside the node's version; both are read-only facts. Three new error codes may come back from `arbor admin migrate` only (not from a route): `conflict.migrate_skips_release`, `conflict.migrate_nodes_behind` (retryable) and `conflict.migrate_nodes_running` (retryable).
