# 2027-01-01: the revision check reads what an agent accepts (`docs/2026-12-26-design-attachments.md`, wave A3)

One refusal the console can show on a publish; no route changed.

| Where | Old | New |
|---|---|---|
| the operator's strict publish of a revision and the draft's review and publish | `req.invalid.settings` with the details it had | also, for an agent whose `accepts` its model cannot take: a detail per declared type, `field` `agents.<agent>.accepts.types[<i>]`, `code` `ceiling` (the type is outside the node's `attachments.types`) or `model_cannot_take` (a model in the agent's policy does not carry the type; a converter does not change it yet); the `message` names the agent, the type, the model and the way out |
| a request with an image or file over the model's stated limit | the provider refused it | the part is sent as a line of text saying it was over the model's limit; the request goes on |
