# 2026-12-29: a caller without `sessions:approve` is never offered an approval (`domain.ScopeSessionsApprove`; `docs/model.md` §4.1)

A deployment can take the new coarse scope `sessions:approve` from an audience (an `--audience-scopes` row that leaves it out). A caller whose sign-in lacks it may use sessions and may never answer an approval. No shape changes: the answer is refused where it was, and what the reads say follows it.

| Where | Old | New |
|---|---|---|
| `GET /v1/me`, `scopes` | the user scopes were `sessions:create`, `sessions:read`, `sessions:write` (and `packages:read`) | `sessions:approve` is among them for every audience with no row, and for an outside issuer's identity |
| the answer to an approval (`POST …/agents/{agent}/calls/{call_id}`, a posted `client_event` of subtype `call_answer` or `approval`, an A2A `SendMessage`) by a caller without the scope | accepted when the caller was the addressee or the approval had none | 403 `auth.forbidden`, reason "this caller may not answer approvals …", detail `{field: "scope", code: "approve_scope", value: "sessions:approve"}`; A2A answers a JSON-RPC error with the same reason |
| `may_answer` on a need (`view/session/overview`, `views/home`, the activity's needs), and the listing `GET …/sessions/{id}/calls` | true for the addressee, an operator, or anyone when it names none | false (the listing leaves it out) for an approval when the caller lacks the scope, whoever the caller is, an operator included; a client call and external work are as before |

The console should not show an approve or deny control where `may_answer` is false (it already follows that field), and may show the reason above when a refused answer comes back. `DEV_TOKEN_SCOPES` in `web/src/design/console/identity.ts` names the three scopes a development token is minted with; the node adds the audience's row to a token's scopes, so a development token holds the approval scope on a node with no row for its audience.
