# 2027-01-02: erase, purge and export carry the files (`docs/2026-12-26-design-attachments.md`, wave A7)

What the console can show and must follow; no route is removed or renamed. All new fields are additive.

| Where | Old | New |
|---|---|---|
| `POST /v1/admin/apps/{app}/participants/{subject}/erase` answer | `{app, subject, secrets}` | also `sessions` (the sessions whose homes were searched), `blobs` (files the person made that were deleted) and `derived_kept` (files agents made of them that stay: the converter's text is the partition's) |
| `POST /v1/admin/sessions/{id}/purge` answer | `blobs` | also `attachments` (how many of the blobs were files, absent when none) |
| `POST /v1/admin/sessions/{id}/archive` answer | `{session_id, archived, archive}` | also `attachments` (files that stay in the home until the purge) |
| partition erase answer | `blobs` | also `attachments` |
| `POST /v1/admin/check/residue` body | `{app, partition, sessions, imported_sessions, actors}` | also `subject`: a participant's erase's person; the sessions stand and the check names the files they made (`residue.participant_blob`) |
| an export (`GET …/archive`, the quality case's file) | rows and state documents | archive format 25: also a `blob` section, the files the rows name (bytes base64) |
| a session import's answer | `{session, agents, …}` | also `blobs` (stored) and `missing` (attachment refs its messages name that no file answers for) |
