# 2026-12-29: a node may read the caller's token from a cookie

A node started with `--auth-cookie <name>=<scheme>` (or `arbor.WithAuthCookie`) reads the caller's token from that cookie when the request has no `Authorization` header (`docs/model.md` §4.4, "The auth cookies"). Nothing in the API's shape changes; the console needs one thing.

The console sends no header when `arbor.token` is empty, so on such a node a request made from the console's own origin is already authenticated by the cookie, and `GET /v1/me` answers the signed-in person. But the console decides "signed in" from `arbor.token` alone, so it shows the person as signed out. Ask the node instead: after load, with no token in `arbor.token`, call `GET /v1/me` and show the person it answers when `subject` is not `anonymous`. The token drawer and the sign-in link stay as they are for a node that publishes `auth.sign_in`.

| Where | Old | New |
|---|---|---|
| signed-in state | `arbor.token` non-empty | `arbor.token` non-empty, or `GET /v1/me` names a subject other than `anonymous` |
| a write refused for another origin | not possible | 403 `auth.forbidden.cross_origin` (only a page on another origin gets it; the console's own origin never does) |

The cookie never counts on a request from another origin, so a console served from a different origin than the node (a listed `--cors-origins` origin) stays signed out: it must send the token as a header.
