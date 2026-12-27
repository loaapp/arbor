# 2026-12-27: a step's state note names its state by `digest`, not `sha256`

A step's `arbor.state` note and the served state of a step were `{sha256, before?}`; they are `{digest, before?}`. On a node that seals content (content encryption C6) the digest is a keyed HMAC of the state under the session's scope, so it is no longer the SHA-256 of anything a reader can recompute; on a node that seals nothing it is still the SHA-256 in hex. Treat it as an opaque name, compared for equality only within one session or its forks.

| Where | Old | New |
|---|---|---|
| `view/ledger/{step}` `state` | `sha256?`, `before: {sha256, document?}` | `digest?`, `before: {digest, document?}` |
| `view/ledger` row `notes[]` of type `arbor.state` | body `{sha256, before?}` | body `{digest, before?}` |
| the archive's `state` section | `{sha256, document}` (format 23) | `{digest, document}` (format 24) |
| `testdata/views/*.json` | `sha256` | `digest` |

The console's types still read `sha256` (`web/src/design/data/api/journalWire.ts`, `api/ledger.ts`, `ledgerViews.ts`, `pages/session/LedgerStep.tsx`, its fixtures): rename them with this entry. The blob ref of a state, `art_<digest>`, is the same string; a participant never reads it.
