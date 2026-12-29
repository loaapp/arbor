# 2026-12-29: a control field that holds personal data is refused, when the node runs a PII detector

A node started with `--pii-detector builtin` (or by an embedder with `arbor.WithPIIDetector`) asks the detector about the fields it stores in clear, and refuses a value it flags. A node with neither flags nothing and none of this appears. No setting, no served read shape and no existing route changes; the console meets two new error codes on three writes.

| Write | Field in the error's `details[].field` | New refusal |
|---|---|---|
| `POST /v1/apps/{app}/sessions` (and the ingress open) | `external_id`, `labels.<name>` | `req.invalid.pii` (400) |
| `POST …/roots/{root}/instances` | `key` | `req.invalid.pii` (400) |
| memory note write (`PUT /v1/apps/{app}/m/memory/notes/{key}`, the tool and the method) | `key` | `req.invalid.pii` (400) |
| any of the three, detector unreachable | none | `unavailable.pii_detector` (503, `retryable: true`) |

`req.invalid.pii`'s `details[]` holds one entry per field: `{field, code: "pii", message: "holds personal data (card 1, email 2)"}`. The message names kinds and counts and never the text, so a form can splat it onto the field as it does a validation detail. A form should say, next to an external id, a label or a note key: "this field is stored in clear and is searchable; put personal data in the message or the note's text, which is sealed".

| Code | Show |
|---|---|
| `req.invalid.pii` | the field's error, as above; not retryable until the value changes |
| `unavailable.pii_detector` | "the detector could not check this value; try again", retry allowed |

Kinds today (the built-in detector): `card`, `iban`, `ssn`, `email`, `phone`. An embedder's detector may name others; show the kind as given.
