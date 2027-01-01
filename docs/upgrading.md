# Upgrading a node or a fleet

How an operator takes a database from one Arbor to the next: back it up, plan, apply, roll the nodes, and (when a release asks for it) contract. The design is `2026-12-29-design-migrations.md`; this page is the procedure. It describes what `arbor admin migrate` does today (waves M1 to M7); what the later waves add is marked **not built yet**. Before the first production release no migration of a real store exists (every store's version 1 is a marker, wave M8 cuts the baseline), so an upgrade of that kind is still "delete the database" (`CLAUDE.md`, "No backwards compatibility"); the procedure below is the one that applies from the baseline on, and the SQLite half already protects a file.

The rules the node keeps, whatever the database:

- **A node never migrates.** At its start it reads the database's versions and runs, or refuses with a code that names the command: `conflict.schema_behind` (run `arbor admin migrate`), `conflict.schema_ahead` (run a newer Arbor), `conflict.schema_diverged` (the database was made by another build of this release), `conflict.schema_outdated` and `conflict.procedures_outdated` (the shape differs). `arbor dev watch` is the one exception, for its own SQLite file (below).
- **Migrations are up only.** There is no down. The way back from a bad upgrade is the previous binary on an expanded database (Postgres, below) or the backup (SQLite, and Postgres's own).
- **One migrator at a time.** `migrate` takes a lock and is refused with `conflict.migrate_running` (retryable) while another migrator holds it.

## Postgres, one release to the next

### 1. Back up

`arbor admin migrate` does not back a Postgres database up: a copy of a live fleet's database is the database's own tooling's, and the right one depends on where it runs. Take one the way you would restore from:

- a managed service's snapshot (RDS, Cloud SQL and the like), taken now, or the point in time the service lets you restore to; or
- `pg_dump --format=custom --file arbor-<date>.dump "$ARBOR_STORE"`, which is consistent without stopping the nodes (it reads one snapshot) and restores with `pg_restore --clean --if-exists --dbname <empty database> arbor-<date>.dump`.

Two things the dump does not hold, and a restore needs:

- **The root key** (`--master-key-ref`). Sealed content is opaque without it (`2026-12-26-design-content-encryption.md`); keep the key where the backup is kept, apart from the dump.
- **The blob store** (`ArtifactStore`: artifacts, archive files, kept state documents). It is not in the database; snapshot or sync it at the same moment.

A restore replaces the database, so the nodes of the old version go back with it. Prove the backup once: restore it into a scratch database and run `arbor admin migrate --check` against that with the binary you are leaving.

### 2. Plan

With the **new** binary, pointed at the database (`--store postgres://…` or `ARBOR_STORE`):

```
arbor admin migrate --plan
arbor admin migrate --check; echo $?
```

`--plan` prints, store by store, the version the database holds and the one this binary has, and each step's kind and SQL. It writes nothing: no table, no lock. Read the SQL. `--check` exits 0 when the database is at this binary's version and fails with the refusal's code otherwise (exit 5, the conflict category; `--json` puts the code in the envelope on stderr, so a script tells `schema_behind` from `schema_ahead`). A step's **kind** says what it does to the nodes still running:

- `expand` adds (a table, a nullable or defaulted column, an index). The previous release's nodes keep serving on the migrated database.
- `data` rewrites rows; the floor does not move.
- `contract` removes or tightens what the previous release no longer uses. It raises the database's floor, so a node older than the previous release is refused (`schema_ahead`).

### 3. Apply

```
arbor admin migrate
```

It takes the migration lock (a session advisory lock; another migrator is refused, never waited for), applies the kernel's embedded SQL first and then each store's missing migrations in order, one transaction a step, and stops at the first failure. It sets `lock_timeout` (5 s) and `statement_timeout` (30 min) on each step, so a migration that waits behind a long transaction fails instead of queueing every writer behind it; rerun it when the blocker is gone. A failed step records nothing and a rerun resumes. A non-transactional step (`CREATE INDEX CONCURRENTLY`) is recorded unfinished first; until a rerun finishes it, nodes refuse the database (`schema_behind` names the step). After a step that adds an index or a column it runs `ANALYZE` on the touched tables.

`--only <store>` limits the run to one store (never a way to skip a store the binary requires: a node still refuses a database any store of which is behind). On Postgres there is no `--no-backup`: nothing is backed up by the command.

The command prints what it applied and the database's versions at the end. A step that fails is a defect of the migration, not of your database: keep the output and stop; the database is as it was before that step.

#### A data step, and the root key

Most migrations are SQL. One that rewrites rows SQL cannot (a JSON shape, a backfill that computes a value) is a **data step**: a Go step the binary carries, listed in `--plan` as `data` with the sealed tables it may read. It runs in batches after the SQL before it, while nodes serve, and changes a row only if the row is still what it read, so a live writer's change is read again, not overwritten.

- **It needs the root key when the database seals its content.** A data step that names a sealed table (the plan lists them) on a database whose content is sealed opens each value through the key source, which is the root key the nodes run with. Give `migrate` the same `--master-key-ref` (or the variable it names) the nodes have. Without it the run is refused before any step is applied, `conflict.migrate_needs_keys` (exit 5), naming the step and the tables: nothing has changed, give the key and rerun. A data step that names no sealed table, and any data step on a database that seals nothing, needs no key. A migration never makes, rotates or replaces a key, and changes no digest: those are `arbor admin recrypt`'s, a separate command and a separate run.
- **It is resumable.** The step's cursor and lease are a record in the secret plane (`migrate-job.<store>.<version>`, a node record: no reference reads it, no secret is written under it), renewed at each batch. A run that is killed, or whose step fails, leaves the step's version row unfinished, so nodes refuse the database (`schema_behind` names the step) until `arbor admin migrate` is run again; it resumes at the cursor of the last saved batch, and the batch that was in flight is done again (a step is written to leave a finished row as it is). A run that dies without giving its lease back is followed by one that is refused, `conflict.migrate_running` (retryable), until the lease lapses (two minutes), and then resumes. The record is deleted when the step ends.
- **The SQLite backup covers it.** A data step on a file is undone, as any step is, by the backup taken before the run.

### 4. Roll the nodes

Start the new binary on one node, watch it (`/healthz`, the node's reflection, the logs), then replace the rest. Two releases may run on one database at once, **adjacent** schema releases only, never R and R+2. A node of the old release finds a database that is ahead of it and runs if every row above its version names a floor at or below its own release, and refuses with `schema_ahead`, naming the release to run, if not. That is how an expand migration is safe to apply before the fleet rolls, and why a rollback is cheap: stop the new binary and start the old one. The old node logs once that the database is ahead.

If the new release is bad after the fleet rolled, roll the binary back the same way, as long as no contract migration has run. After one, the old binary is refused and the way back is the backup of step 1.

### 5. Contract

A contract migration is a release's last step, run a release later than the expand it finishes, and only when no node of an older release is left: its floor refuses them. It has a flag of its own, so that a deploy's ordinary `migrate` never runs one:

```
arbor admin migrate --plan --contract   # the contract step, and what it needs of the nodes
arbor admin migrate --contract          # apply it
```

Without `--contract`, a run applies each store's steps up to its first contract step and reports the rest as **deferred** (the plan marks them too); the database is then at a version this release's binary runs on, and `--check` does not call it behind. With the flag, on Postgres, `migrate` first lists the nodes registered on the database, from the fleet's reflection in the ephemeral store (each node reflects the schema release it is) and from the database's own connections (a node names its pool `arbor/<schema release>/<node id>`), and refuses with `conflict.migrate_nodes_behind`, naming the nodes, while one is older than the step's floor, or cannot be shown to be newer (a node that reports no release is behind any floor). Nothing is applied. If the nodes cannot be listed the run fails `unavailable` rather than assume none: retry it. The procedure is: every node on the new release (`/healthz` or `GET /v1/admin/nodes` on each), then `arbor admin migrate --plan --contract` and read the contract step, then `arbor admin migrate --contract`.

If a node of the old release is up anyway (a node on another network, one the listing could not name), it does not keep working on a database it cannot run on. Each node asks the database again at every reflection tick (`--reflect-interval`); when the database's floor has risen above its release it **drains**: the turn in flight ends as any turn does, its residents give their leases back, it claims nothing new, `/healthz` answers `conflict.schema_ahead` (409) so a load balancer takes it out, and its reflection says `schema.draining`. It does not exit: stop it, and start the release the refusal names. A check that cannot read the database (it is down) changes nothing; the node's ordinary unavailable handling applies.

### What the fleet does during the upgrade

Nothing needs stopping for an expand. The window between step 3 and the end of step 4 is the one where nodes of both releases run; keep it short, and do not run two upgrades at once.

### Skipping a release on Postgres: `--offline`

A live fleet crosses one schema release at a time: a database last migrated by release R refuses a run that would apply R+2's steps (`conflict.migrate_skips_release`, naming the releases between), since R's nodes would meet a database two releases ahead. Install and migrate each release in turn. When the whole fleet is stopped there is nothing to protect, and `arbor admin migrate --offline` applies the migrations of every release in one run. It is refused (`conflict.migrate_nodes_running`, naming the nodes) while any node is registered, by the same two listings as `--contract`'s: wait for a stopped node's connections to close. A database with no version rows yet (an empty one) is any release's to begin, and is not a skip. `--offline` says nothing about contract steps: add `--contract` to apply them.

## SQLite, one node

A SQLite node is one process on one file, so there is no skew and nothing to roll: stop the node, migrate, start the new binary.

```
arbor admin migrate --plan          # what would run
arbor admin migrate                 # the backup, then the steps
```

- **The command refuses while a node holds the file.** A node keeps an exclusive lock on `<database>.lock` as long as it runs (with its pid in it); `migrate` asks for the same lock and is refused with `conflict.migrate_running`, naming the pid. Stop the node first. The lock dies with the process, so a crashed node leaves nothing to clear.
- **It backs the file up first.** Before its first step, when there is something to apply to a database that held tables before this run, it writes `<database>.pre-migrate-<from>-<to>` beside the file (`arbor.db.pre-migrate-11-12`). Versions are per store, so the numbers are sums: `from` is the total of the versions the database holds across all stores (the migrations it has applied), `to` the total the binary lists. `11-12` is a database with eleven applied migrations and a binary listing twelve. It is taken before anything writes to the file, through a read-only connection, so it is the database exactly as you had it (a table this binary creates that your file lacked is not in it). The copy is `VACUUM INTO`, a consistent read that is right under a live WAL (never a file copy), written under a `.partial` name and renamed when whole, in the database's own mode (it holds sealed content and the clear control columns, so it is as sensitive as the database). A name already taken gets `.2`, `.3`: **a backup is never replaced, and nothing deletes one**. Delete the old ones yourself when you no longer need them. The command prints the path; a failed run names it in its error (and in `--json`'s details as `backup`).
- **It checks the room first.** The disk holding the directory must have the database's size plus its `-wal` file free (what a `VACUUM INTO` can take at most). Without it the run is refused before any step, `limit.migrate_backup_space` (exit 7), saying how much is needed and free. Free the space, or accept having no backup: `arbor admin migrate --no-backup --yes`. `--no-backup` without `--yes` is refused (exit 2) before anything runs: the copy is the undo of a migration.
- **To undo a run** (a step failed in the middle, or the result is wrong): stop the node and the command, remove `<database>-wal` and `<database>-shm` if they exist, and copy the backup over the database: `cp arbor.db.pre-migrate-11-12 arbor.db`. The restored file is the backup byte for byte and the previous binary opens it. A transactional step that fails leaves nothing; a non-transactional one may leave its first statements and an unfinished version row, which is what the backup is for.
- **A database several releases behind** migrates in one run through the releases between: a file has no fleet, so SQLite chains, each step in its own transaction as always, with no flag. (Postgres does not: see `--offline`, below.)
- **`arbor dev watch`** migrates the project's local database (`~/.arbor/projects/<name>/arbor.db`) by itself at its start, after the same backup, and says so on stderr (the count of steps and the backup's path). It does it only for a database that is *behind*; one from a newer Arbor, one whose history is not this binary's, and a shape that differs are refused as any node refuses them (`arbor dev reset --yes` is the developer's way out of the last). A database already at the binary's version is not touched.
- **Rebuilding a table.** SQLite cannot change a column's type or a constraint in place. A migration that must does it as `domain.TableRebuild` (create the new table, copy, drop the old one, rename, make the indexes again) in a data step, beside the Postgres `ALTER` in the migration's Postgres SQL. The runner turns foreign keys off for the step, checks them before the step commits and fails it (nothing applied) if a row lost its parent. The shape comparison against the head DDL is what proves a rebuild kept every column and index.

## Archives

An archive file (a closed session kept in the blob store) has a format version of its own, apart from the database's. A node reads every version from the baseline's (`archive.Baseline`) through a chain of line upgraders, so an upgrade never asks an operator to rewrite or purge an archive: a file a past release wrote imports and reads as the current one. A file **below** the baseline's version (written before the first production release) is refused, `conflict.archive_outdated`, and the session is purged as before. While nodes of two releases run on one database, the writer keeps to the version the older one reads (`arbor_migration_state`'s `archive_write_version`), so no file is written that a node of the fleet cannot read. **Not built yet:** the baseline is not cut (wave M8), so today the baseline and the current version are the same number and the chain has no link.

## What a failed upgrade looks like

| the node or `migrate` says | it means | do |
|---|---|---|
| `conflict.schema_behind` | the database is below this binary | `arbor admin migrate --plan`, then `arbor admin migrate` (stop the node first on SQLite) |
| `conflict.schema_ahead` | the database was migrated by a newer Arbor, past this binary's floor | run the release the reason names; do not migrate backwards |
| `conflict.schema_diverged` | the database applied a different migration than this binary has (a development build, a patched tag) | run the binary that made it, or restore the backup |
| `conflict.schema_unversioned` | tables and no `arbor_migration`: the database predates the migration path | restore from a backup, or start fresh |
| `conflict.schema_outdated`, `conflict.procedures_outdated` | the versions are right and the shape is not | the database was changed by hand or by another build: `arbor admin migrate` replaces routines and views; for anything else restore |
| `conflict.migrate_skips_release` | the run would cross two schema releases on Postgres (the database is at R, the binary's steps are R+2's) | run each release's `arbor admin migrate` in turn, or stop every node and use `--offline` |
| `conflict.migrate_nodes_behind` | a contract step's floor is above a registered node's release (or the node reports none) | roll or stop the nodes it names, and rerun `--contract` (retryable) |
| `conflict.migrate_nodes_running` | `--offline` and a node is registered | stop the fleet, wait for its connections to go, rerun (retryable) |
| `conflict.migrate_running` | another migrator, or on SQLite a node, holds the lock | wait for the other, or stop the node, and rerun |
| `conflict.migrate_needs_keys` | a data step reads sealed content and this run has no root key | give `migrate` the node's `--master-key-ref` and rerun: nothing was applied |
| `limit.migrate_backup_space` | the disk cannot hold the SQLite backup | free the space, or `--no-backup --yes` |
