# 2026-12-29: a control field the PII detector flags is stored sealed, found by its digest

A node started with `--pii-detector builtin` (or by an embedder with `arbor.WithPIIDetector`), and content encryption on, stores a control field the detector flags (an external id, a label's value, an instance key a caller chose, a memory note's key) sealed, with a keyed digest in the place of the text, and finds it by that digest. A node with no detector flags nothing and none of this appears. No setting and no route changes; the reads the console already calls give the text back to a caller who may see it, as they always did.

| What | What the console sees |
|---|---|
| a session's `external_id`, a label's value | the text, as before (opened on the read); the stored form is `pii1.<digest>` and is never served |
| an instance's `key` (`instances` list, an actor's `instance_key`) | the text, as before |
| an instanced actor's `name` (`ticket[…]`) | **the digest form**, `ticket[pii1.<digest>]`, when its key was flagged: show `instance_key` where there is one, and the name as the actor's handle where there is not. A key that was not flagged is in the name as before |
| a memory note's `key` | the text, as before |
| a span's `session.label.<name>` attribute | the digest form of a flagged label's value, never the value |
| the `arbor.labels` note of a step (ledger, activity) | the digest form for a flagged value, the value for any other |

One new error: a key, an external id or a label's value that is not flagged but **begins with `pii1.`** is refused, `req.invalid.pii_form` (400), `details[].field` the field (`external_id`, `labels.<name>`, `key`), `code: "reserved"`. A form can say "this text is reserved". The other refusal of a flagged value that an earlier draft of this wave described (`req.invalid.pii`) does not exist: a flagged value is accepted and sealed.

`unavailable.pii_detector` (503, `retryable: true`) is a write of any of those fields while the detector cannot answer; nothing is written. Show "the detector could not check this value; try again".

A node that has a detector and seals nothing does not boot (`req.invalid`, field `pii_detector`).
