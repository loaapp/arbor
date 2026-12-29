# The production migration path

Type: design. Status: accepted 2026-12-29; the owner took every recommendation in §15 (M-D1 to M-D8). Nothing built by this document. Size: **L** (eight waves, M1 to M8, §14). Public specs only.

CLAUDE.md's "No backwards compatibility" ends with the first production release: "The first production release must ship a migration path (versioned, approved migrations whose entry point is this check), and this section's rule ends with it" (owner, 2026-11-18). Two later rulings shape it: a live fleet's upgrade "goes version to version" (owner, 2026-12-15, "kind of like Kubernetes"), and migration stays separate from a node's start. The order of work is encryption, then this, then attachments (owner, 2026-12-26 and 2026-12-28). Encryption is built (C1 to C11), so what a migration may do to a sealed column is settled by the code and §7 only has to say how to live with it. Where this document and the code disagree, the code wins; file references are to `main` at 2026-12-29.

§1 is what exists. §2 what a version is. §3 how a migration is written and approved. §4 how CI proves one. §5 the entry point. §6 fleet upgrades on Postgres. §7 data steps and sealed content. §8 SQLite. §9 archives and the other stored formats. §10 the planes and modules. §11 the release gate. §12 where the old rule ends. §13 what is left out. §14 the waves. §15 decisions for the owner.

## 1. What exists

- **Eleven SQL stores**, each with its own tables, its own bootstrap and two drivers: the kernel, the catalog, the directory, the secret plane, and the artifacts, coding, connections, memory, outbound, quality and schedules modules (`schemaStores()` in `schema_check.go`). A store's DDL is a function (`Schema()`), `CREATE … IF NOT EXISTS`, never an `ALTER`. The in-memory stores have no schema.
- **The kernel on Postgres** is two files, `store/postgres/sql/001_schema.sql` (568 lines, the tables, indexes and the ledger sequence) and `002_procs.sql` (5,152 lines, every function, procedure and view, `CREATE OR REPLACE`). Only `arbor admin migrate` applies them (`Migrate` in `external.go`, `postgres.MigrateFS`): it first runs `checkRoutinesBeforeMigrate`, which refuses a routine or view an older Arbor made that `CREATE OR REPLACE` cannot change, then runs each file as one command, so a file applies fully or not at all. A node only connects. Every other store creates its own tables when its constructor runs, on both drivers, and SQLite's `Open` applies the kernel's schema itself.
- **The check** (`schema_check.go`, `schema_defs.go`) runs after each store's create, on every command that opens a store (`TestEveryStoreSchemaIsChecked`). It builds the store's DDL in a throwaway database (SQLite in memory; Postgres in a schema made and rolled back inside a transaction) and compares table by table, column by column, then views, indexes, defaults, constraints and, for the kernel, routines (`RoutineDiffs`). It answers `conflict.schema_outdated` (a difference `CREATE OR REPLACE` cannot bring up: delete the database) or `conflict.procedures_outdated` (a body, a missing routine or view: run `arbor admin migrate`). It migrates and repairs nothing.
- **Archives** carry `archive.Version` (24 today; its comment is the history of the bumps) and the reader accepts exactly that one: any other is `VersionError`, and `conflict.archive_outdated` tells the operator to purge the session. Today that is acceptable because no archive outlives the database that indexes it.
- **Sealed content** (`docs/2026-12-26-design-content-encryption.md`): a sealed value is text `enc1.<alg>.<keyid>.<body>`, self-describing, so a migration can copy it byte for byte between columns and rows of one scope. The kernel's `ledger_blob.sha`, the artifacts' `ref` and the state notes' `digest` are keyed digests of plaintext. `domain.SealedTable` (used by `content/recrypt`) says, per table, which columns hold sealed values and of what class. `arbor admin recrypt` is the one command that changes keys, algorithms or the digest key, as a resumable job kept in the secret plane.
- **The release workflow** (`.github/workflows/release.yml`): a `v*` tag runs `decide`, then `integration` (ci.yml's integration job on the tag's tree), then `build`, `sign`, `publish`, `tap`. No tag publishes without a green integration run on its commit. Nothing in it looks at a schema.

What is missing: any record in the database of which version of the schema it holds. Today a database is "right" only because its shape equals the binary's; a node cannot tell "older, migrate me" from "damaged", and there is no way to change a table that holds data.

## 2. What a version is

**One version per store, and a binary names the version of each store it needs.** The stores already own their tables, their DDL and their constructors, and the rule that "no code assumes a catalog or directory write shares a transaction with a kernel write" means no cross-store step has to be atomic. Per-store versions let the connections module add a column without touching the kernel's history, and keep each store's migrations in its own package, beside its `Schema()`. A single number per binary would make every change to any store one numbered step of one shared history, and merge conflicts in it would be daily.

A binary is described by a **schema manifest**, a small file generated into the tree (`schema.lock`, §3): for each store, its head version and the checksum of each of its migrations. The binary's *schema release* is its position in `schema.lock`'s list of releases (§6): the tags that carry at least one migration.

**Where a database says what it holds.** One table, `arbor_migration`, in the database every store shares (the kernel's database on Postgres; the one file on SQLite; no store owns it, and the schema check ignores tables no store creates, as it does today). One row per applied migration:

| column | meaning |
|---|---|
| `store` | `kernel`, `catalog`, …, the same names `schemaStores()` uses |
| `version` | the migration's number in that store, from 1; primary key with `store` |
| `name`, `checksum` | its file's name and the SHA-256 of its content; a node and `migrate` refuse a row whose checksum is not the binary's for that version (an edited migration) |
| `kind` | `baseline`, `expand`, `contract` or `data` (§6) |
| `floor` | the oldest schema release whose binary still works on a database holding this row (§6) |
| `release` | the schema release that introduced it (`v1.2.0`) |
| `started_at`, `applied_at` | `applied_at` is null while a non-transactional step is mid-way (§3) |
| `binary` | the version string of the binary that applied it, for the operator |

A store's current version is the highest `version` with `applied_at` set. A second table row set, `arbor_migration_state`, holds the few facts that are not a migration: the archive write version (§9) and the schema release of the last applied migration. A fresh database is made by the head bootstrap (the `Schema()` functions exactly as today) and **records every migration up to the head as applied, with the baseline's checksum**: a new install never replays history, and the head DDL stays the one place that says what a database looks like.

So the repository keeps two things for each store, and CI proves they agree (§4): the head DDL (what a fresh database is), and the migrations since the baseline (how an old one becomes it). This is Rails' `schema.rb` plus migrations, and Atlas's "desired state" beside versioned files; it is what the owner's "fresh bootstrap at N must equal bootstrap at N-1 plus migration N" asks for.

**What counts as a schema change**, so that it needs a migration: a table, column, index, constraint, view or sequence; a routine or view of the kernel (Postgres), by the rules of §6; a default; and a **shape of a stored JSON document** that a reader parses (`session.params`, `turn_step.notes`, a payload head, an `arbor.state` note, the settings documents, a manifest). The last is the likelier change and the one a DDL comparison cannot see; §3's rule for it is the point of the document.

## 3. How a migration is written and approved

**A migration is a pair of files per driver, up only.** `<store package>/migrations/NNNN_<name>.postgres.sql` and `NNNN_<name>.sqlite.sql`, embedded in the store package and exported as `Migrations() []domain.Migration` beside `Schema()`. Both drivers are required (every SQL store has both; a migration with one missing fails the build), because a divergence between the drivers is the failure the contract suites exist to prevent. `domain.Migration` is `{Store, Version, Name, Kind, Floor, SQL map[driver]string, Data func(...), NonTransactional bool}`; `domain` holds the type and imports nothing of ours, the stores export values of it, the root runs them. A store that has no migration yet exports an empty list.

**Up only, no down** (§15, M-D3). A down migration is code nobody runs until the worst day and that no test of a populated database exercises. The recovery plan is the same one Kubernetes uses: the expand/contract rule (§6) keeps the previous binary working on the new database for one release, so the undo of a bad release is to roll the *binary* back, and the undo of a bad migration is a backup restored (§8, §6) or a further migration forward. The runner takes no `down` and no `--to` lower than the current version.

**SQL steps** run each in one transaction (Postgres DDL is transactional; so is SQLite's), so a failing step leaves the version unchanged, as `MigrateFS` does today for a file. A step that cannot run in a transaction (`CREATE INDEX CONCURRENTLY`) says `NonTransactional`, must be idempotent (`IF NOT EXISTS`, `IF EXISTS`), and is recorded with `applied_at` null before it runs, so a half-done one is resumed by the next `migrate` and a node refuses the database meanwhile (`conflict.schema_behind`, naming the unfinished step). The runner sets `lock_timeout` (default 5 s) and `statement_timeout` (default 30 min, a flag), so a migration that waits behind a long transaction fails instead of queueing every writer behind its `ACCESS EXCLUSIVE` request. After a step that adds an index or a column it runs `ANALYZE` on the touched tables: the plan survey's pins are about plans on analyzed tables, and a freshly migrated one has none.

**Go steps** (`Data`) exist for the changes SQL cannot make: a rewrite of a JSON shape, a backfill that computes a value. They are the subject of §7, because they are where sealed content makes a migration hard.

**Approval.** A migration is approved by the owner (or the coordinator on the owner's delegation, as for any store change) and is immutable once released. Mechanically:

- `schema.lock` (committed, at the repository root) lists every migration of every store with its checksum and, once a tag is cut, its release. A pull request that adds or changes a migration changes `schema.lock`; `.github/CODEOWNERS` names the owner for `schema.lock` and every `migrations/` directory, so the pull request needs that review (the repository requires no other review today, CLAUDE.md "Landing a change", and this is the one place it asks).
- A migration listed in the previous tag's `schema.lock` may not change (CI compares the two files, and the node's checksum refusal catches the rest). A mistake in a released migration is fixed by a new migration, never an edit.
- The pull request's description states the migration's kind and what a binary of the previous release does against the migrated database (§6), since reviewers read it in place of a handoff.

**Rules for an expand migration** (the kind that runs before the fleet rolls), checked by a linter in CI (§4): add a column only nullable or with a constant default (Postgres 11 and later add it without a rewrite); add an index `CONCURRENTLY` (Postgres) on a table that can be large; never `DROP`, `RENAME`, change a type, add `NOT NULL` or a `CHECK` without `NOT VALID` then `VALIDATE`, in the same release the previous binary still reads the thing. Drops, renames and tightening belong to a contract migration (§6).

**A JSON document's shape changes by the same two phases.** The reader of release R accepts the old and the new shape; the writer writes the new one; a data step (or the document's own next write) brings old rows over; release R+1's contract migration removes the old branch from the reader. This is the one place the "no 'read the old shape if present' branches" rule of today's CLAUDE.md is lifted (§12): a reader may tolerate the previous shape *only where a migration of the same release names it*, and the branch is deleted by the next. The archive's line upgraders (§9) are the same idea.

**Library or our own runner** (§15, M-D2). golang-migrate and goose give an ordered list of numbered files, a lock and one version row per database; Atlas (an external program with a commercial tier) adds shape diffing and linting. This design needs per-store versions, a compatibility floor, Go steps that run through the node's key source and cipher, the shape comparison `schema_defs.go` already is, and the rule that a node never applies anything. A library would carry the least of those, and its version row would not be per store. The runner is about 300 lines over `database/sql` and pgx, both already dependencies, and the repository's rule ("battle-tested libraries, not hand-written protocols") is about protocols, which this is not. Recommended: our own, borrowing golang-migrate's file naming and Atlas's idea of a lint.

## 4. How CI proves a migration

Every proof runs for every store and both drivers; the SQLite half is a unit test and the Postgres half is an integration test (embedded Postgres, as today).

1. **The golden shape of each version.** A store's shape at version N is a JSON document (tables, columns, indexes, views, defaults, constraints, and for the kernel the routine list), produced by the same functions the schema check uses (`sqliteShape`, `comparePostgres`'s inputs). `schema/shapes/<store>-<driver>-vN.json` is committed when N is released (written with `ARBOR_WRITE_SHAPES=1`, as `web_fixtures_test.go` writes the served views, and the test fails on drift).
2. **Migration equals bootstrap.** For each store, driver and N from the baseline: a database made from `shapes/…-v(N-1)` (built by applying the baseline DDL and migrations 2 to N-1) plus migration N must have the shape of `shapes/…-vN`, and the head must equal the head bootstrap. This is the owner's rule as a test. On a pull request that adds migration N the comparison is also made against `origin`'s base (the base's `Schema()` plus the new migration must equal the pull request's `Schema()`), so a pull request that edits the DDL and forgets the migration fails.
3. **The linter.** A Go test reads each migration's statements (a statement splitter over the file, no parser dependency; `squawk` and Atlas's lint are the prior art, and their rules for Postgres lock levels are the list) and fails an expand migration that drops, renames, retypes, adds `NOT NULL` or an unvalidated constraint, or builds an index without `CONCURRENTLY` on a table `schema/large-tables.txt` names. A migration that must break a rule says so in a `-- lint: allow <rule>: <reason>` line a reviewer reads.
4. **Data survives.** A fixture database at N-1 is seeded (the stress model's seeds and `examples/seed`, closed and archived sessions, a fork, every module's rows), migrated to N, and then must pass: the consistency checker (`usecase/check.go`, which reads the kernel's stores and the modules' rows against each other), the kernel contract suite (`domain/coordtest`) run against it as setup, and the module suites. For a data step: the rows before and after are compared by a test written with the step.
5. **Plans on the migrated database.** The plan survey's pins are measured on a bootstrapped database. A migrated one can differ (an index built later, a column's physical order, statistics). `scripts/plan-survey.sh` gains an environment, `ARBOR_SURVEY_DB=migrated`, that builds each survey's database by baseline plus migrations; the nightly runs the grid both ways, and a pull request that adds a migration to the kernel gets the dispatched integration run and the migrated-database grid before the coordinator's merge word (`40m grid`, as CLAUDE.md asks for a change to `002_procs.sql`).
6. **Sealed data survives.** With a node that seals (the root key from a fixture), the same fixture is migrated and read back through the decorated stores: every value opens, every keyed digest still names its row (`ledger_blob.sha`, `artifacts_version.ref`, `arbor.state`), and `recrypt status` reports the same key versions and digest generations before and after.
7. **A migration fails closed.** For each driver, a test kills a step mid-way (the in-memory fault injection the stores already have: `FailNext` style, here on the runner's Exec) and proves the version row did not advance, a re-run completes, and a non-transactional step resumes.
8. **The skew test** of §6, from the second release after the baseline.

Proofs 1 to 3 and 7 run on every pull request that touches a store, a schema or a `migrations/` directory (`scripts/affected` already selects by import graph; `schema.lock` joins `wholePrefixes`' sibling list so a change to it runs the migration packages). 4 to 6 run in integration (nightly, dispatch, release gate).

## 5. The entry point

`schema_check.go`'s question changes from "do these tables equal what this binary creates?" to **"is this database at my version?"**, answered from `arbor_migration` first and the shape second.

At every store open, after the store ran its create (which, once the baseline is cut, runs only on an *empty* database: §3's bootstrap writes the version rows; a database with tables and no `arbor_migration` is refused):

| the database says | the node does | code |
|---|---|---|
| no `arbor_migration`, tables exist | refuses | `conflict.schema_unversioned`: the database predates the migration path; restore from a backup or start fresh |
| a store's version is below the binary's | refuses | `conflict.schema_behind`: run `arbor admin migrate` (naming the command, the store, found and wanted versions, the release to run it from) |
| a store's version is above the binary's, and the database's `floor` is at or below this binary's release | **runs** (the previous binary on an expanded database, §6) | none; logged once, and shown in the node's reflection |
| a store's version is above the binary's and the floor is above this binary's release | refuses | `conflict.schema_ahead`: this database needs release `vX.Y.Z` or newer; run that binary |
| a non-transactional step unfinished | refuses | `conflict.schema_behind` with the step named |
| a checksum differs from the binary's for an applied version | refuses | `conflict.schema_diverged`: the database applied a different migration than this binary has (a development build, a patched tag) |
| versions right, shape differs | refuses | `conflict.schema_drift`, naming each difference (today's `schema_outdated` with its reason changed: someone altered the database by hand) |

Where the version equals the binary's, the shape is compared as today (`checkSchema` and `schema_defs.go` unchanged in what they compare), and on Postgres the kernel's routines too: `procedures_outdated` folds into `schema_drift`, since after the baseline a routine body that differs from the binary's means a hand edit or a diverged build, not "run migrate". Where the database is ahead and compatible, the shape is **not** compared (the binary cannot know what N+1 added): it checks only that every table and column *it* reads exists, which is the existing per-store comparison restricted to "expected is a subset of live" and "no extra column in a table the binary writes with `NOT NULL` and no default" (a column the old binary would fail to insert around). That second check is the cheap way to catch an expand migration that broke the previous binary, and it is the same check the skew test of §6 relies on.

The codes are in one place (`domain/errors.go`, as `SchemaOutdated` and `ArchiveOutdated` are), each with a constructor that names the command in its reason, and each maps to the CLI's exit code by its category prefix as the other `conflict.*` do. `arbor admin migrate` reports them as well; the node's `healthz` and reflection show the database's versions and the node's.

**`arbor admin migrate`** keeps its name and becomes the real tool:

- `arbor admin migrate` applies, in order, the migrations the binary has for each store that the database lacks, **one schema release at a time** (§6), stopping at the first failure; `--plan` prints what it would apply (each store, version, kind, the SQL) and changes nothing; `--check` exits 0 when the database is at the binary's version, 3 when it is behind, 4 when ahead (for deploy scripts); `--store <name>` limits it to one store (used for a store's own step, never to skip one another store requires).
- It takes the **migration lock**: on Postgres a session advisory lock (`pg_try_advisory_lock` on a key derived from the database name), refused with `conflict.migrate_running` if held; on SQLite the node's lock file (`store/sqlite`'s `Running` check), refused if a node holds it.
- It prints, and records in `arbor_migration.binary`, what it did, and ends with the database's versions. Every leaf takes `--json` (the route is not an HTTP route: it is the root's `Migrate`, as today).
- Order across stores: §10.

A node never applies a migration, at its start or later. Tests and `arbortest` migrate for themselves, as `integtest.NewPool` does today.

## 6. Fleet upgrades on Postgres

During a rolling upgrade two binaries run on one database. Everything here exists so that is safe, with the smallest set of rules a reviewer can check.

**The unit of skew is a schema release.** `schema.lock` lists the releases that changed a schema (v1.0.0 is the baseline; a patch release with no migration is not one). A fleet may run the releases R and R+1 (adjacent in that list) at the same time, never R and R+2: Kubernetes' version skew policy, and the owner's "version to version".

**A migration has a kind, and the kind decides its floor.**

- *Expand* (adds: a table, a nullable or defaulted column, an index, a new routine under a new name, a new view column at the end). The database stays usable by the previous release's binary: `floor` stays what it was.
- *Contract* (removes or tightens what the *previous* release's binary no longer uses: a drop, a rename's old name, a `NOT NULL`, the removal of a retained routine, the old branch of a JSON reader). It raises `floor` to the previous release, so a binary older than that is refused (`schema_ahead`).
- *Data* (a backfill or rewrite, §7): floor unchanged.

A release's migrations are, in that order, expand then data then contract, and **a release never contracts what its own binary, or the previous release's, still uses**: release K's contract drops only what release K-1's code already does not use. A column is added in R (expand; code writes both), the code stops using the old one in R+1, and the old one is dropped by R+2's contract, whose floor is R+1. This is the three-release shape of every expand/contract recipe (Fowler's parallel change; Prisma's and Rails' guides say the same); the brief's contribution is that each step is a `kind` the tooling checks.

**The rolling upgrade, in the operator's order:**

1. Back up (§8 for SQLite; Postgres: the operator's snapshot or `pg_dump`, which the runbook names).
2. With the new binary, `arbor admin migrate --plan`, then `arbor admin migrate`. It applies the new release's expand and data migrations. Nodes of release R keep serving: their check passes because the floor is at or below R (§5). The contract migrations of R+1 are *also* in this binary, and `migrate` applies them **only when every live node reports a release at or above the new floor**: it reads the nodes' reflection (the fleet's per-node record in the ephemeral store, refreshed each `ReflectInterval`; M6 adds `schema_release` and the store versions to it) and refuses with `conflict.migrate_nodes_behind`, listing the nodes, when one is below. On a deployment with no ephemeral store (one node), it asks the node's own `healthz`.
3. Roll the nodes to the new binary one at a time. A new node starts on a database at its own version. An old node that restarts in the meantime also starts.
4. When every node is on R+1, run `arbor admin migrate` again (with the same binary) for any contract migration step 2 deferred.

**A running node keeps checking.** Each node re-reads `arbor_migration` on its reflection tick (one small query). If the floor rises above its release (someone ran a contract migration while it still ran: step 2's refusal was bypassed or its node list was stale), it goes unready, finishes its turns (a step is atomic; nothing runs between steps), refuses new claims and says `conflict.schema_ahead` on `healthz` and in its logs. It does not exit by itself.

**Procedures.** `002_procs.sql` is one file of `CREATE OR REPLACE` today and one fleet-wide body. Under skew the database holds release R+1's routines while release R's nodes call them, so:

- A routine R's binary calls keeps its **name, parameter list and result shape** in R+1. A change to any of those is a new routine (`commit_step_2`) in the expand, and the old one is dropped by a contract migration of R+2 (so the routine list a release retains is part of its migration: `DROP FUNCTION … ` only in contract). New parameters are added only at the end with defaults; result columns only at the end.
- The behavior for R's arguments is R's behavior: R+1's body may do more only where R's caller cannot tell (a new column filled). `CREATE OR REPLACE` cannot change a return type or drop a default, so the `checkRoutinesBeforeMigrate` net still stands, and the ordering above is what keeps it from firing.
- The check: at the database's own version the routine list and bodies must equal the binary's (as now); when the database is ahead it only checks that every routine *it calls* exists with the signature it expects (the kernel store knows its call list; M6 adds a test that every `CALL`/`SELECT` of a routine in the Go stores names a routine in the file).
- Plan changes: a changed statement moves the survey's pins (CLAUDE.md), and a routine that exists twice during a release is measured as both.

**A node of release R against a database at R+1** therefore: runs, reads and writes the tables and routines it knows, never sees the new columns (they are nullable or defaulted, so its inserts work), logs the database's versions, and shows them in reflection. **A node of R+1 against a database at R**: refuses, `schema_behind`, naming `arbor admin migrate`.

**Archives written during skew.** A release that bumps `archive.Version` must not write the new format while a node of the previous release may need to read it: §9's write version.

**Proof.** The skew test (M6, `tests/skew`, an integration test, from the second schema release on): a node built from the previous tag (its release asset, fetched by the workflow, or built from a worktree at the tag) and a node from the tree on one Postgres (as `two-nodes-valkey` runs two nodes on one database today), the database migrated by the tree's binary, `arbor soak` driving sessions through both, forks, archives and a module's calls included, and then `usecase/check.go` reads the database clean and the consistency checker's residue is empty. It fails the day a migration or a routine change breaks the previous binary. Before the second release it runs against a synthetic pair (the baseline and a test-only migration), which is also what proves the runner.

## 7. Data steps and sealed content

A migration step cannot read a sealed column: without the scope's key a sealed value is opaque text, and SQL runs inside the database, which holds no key by design (§1 of the encryption brief). The rules follow from that.

1. **A SQL step never reads inside a sealed value.** It may add, drop and index columns around one, and copy a sealed column to another column of the *same class* byte for byte (a rename done as add, copy, drop, across expand and contract). It may not compute from a sealed column, filter on its content, or write to it a value of its own making. A test enforces it from `domain.SealedTable` (the tables and columns recrypt walks): a migration whose statements name a sealed column other than as a whole-value copy or in DDL fails the linter (§4, proof 3), unless it carries `-- lint: allow sealed-read: <reason>`.
2. **A Go step may.** `Data` runs in `arbor admin migrate`, which already takes the node's configuration and so the key source (`--master-key-ref`, or the embedder's key service), and builds the same decorated stores a node does. It reads and writes through them, so it sees plaintext and seals with the current key. Without a key source on a node that seals, `migrate` refuses a data step that touches a sealed table, `conflict.migrate_needs_keys`, naming the step; a step that touches none runs without.
3. **A migration never changes a key, an algorithm or the digest key.** Those are `recrypt`'s (rotation, `replace-digest-key`, retirement), with their own job and lease; a migration that would need one is two commands in the runbook, not one step.
4. **A migration never changes the plaintext of digest-named content in place.** `ledger_blob.sha`, an artifact's `ref` and a state note's `digest` are keyed hashes of plaintext, referenced from `entries_ref`, `payload_ref` and the notes (plain and sealed); changing a value changes its name and every reference to it, which is what a fork's rewrite does at O(session). A data step that must change such content writes the new blob and repoints the references in one transaction per session, the shape `content/recrypt` already has for a replaced digest key, and is reviewed as the expensive thing it is. The rule of thumb for authors: add a *new* optional member, never reshape an old one.
5. **A data step is resumable and bounded.** It works in batches by a cursor, kept in the secret plane as a node record the way recrypt's job is (`domain.Node…Prefix`, put under compare-and-set, a lease renewed per batch), so a node that dies mid-step is resumed by the next `migrate`, and the version row's `applied_at` is set only when the cursor reaches the end. It is idempotent on a re-read of a row it already changed.
6. **A data step on a live fleet is a backfill, not a lock.** It runs after the expand, while nodes serve; every write it makes goes through the compare-and-set the stores' recrypt plane uses (the update names the text it read), so a live writer's row is read again, not clobbered.
7. **Sealed or not, the plane is declared.** A data step names the `SealedTable`s it touches; the proof of §4.6 runs for those.

What does not need a step: most changes. The encryption design keeps every control column clear and every content payload a JSON member of a sealed head, so a new member is a new key of a sealed JSON string: no migration, only the reader's tolerance (§3). The rule that keeps the number of data steps near zero is "add a member, backfill never": prefer a reader that handles the absence.

## 8. SQLite, single node

SQLite is the single-node and personal mode (CLAUDE.md's two modes), and "node never migrates at start" is the owner's ruling for a fleet. A single file with one node has no skew, no second binary, no floor to protect.

- **By command.** `arbor admin migrate` works on the file as it does on Postgres (the same runner, the same `arbor_migration` table in the file), and a node on a database that is behind refuses with `schema_behind` naming it (§5). Recommended, for the first release, over a migrate-at-open: the failure a surprise migration at open causes is a node that will not start in front of a customer, and the command costs one line in the install and upgrade notes (§15, M-D5). `arbor dev watch` (a local development tool on a project's own file) is the exception: it migrates its own file at start, after a backup, since its data is the developer's.
- **Offline.** The command takes the node's lock file and refuses `conflict.migrate_running` while a node holds it (`store/sqlite/lock_unix.go`'s `Running`, which `arbor admin clone` already asks). There is nothing to roll.
- **Backup first, by default.** `migrate` writes `arbor.db.pre-migrate-<from>-<to>` beside the file with `sqlite.Backup` (`VACUUM INTO`, a consistent copy that does not copy a file under a live WAL) before it applies a step, checks the destination has the space (the file's size), and names the backup in its output. `--no-backup` skips it and requires `--yes` (a destructive flag, CLAUDE.md). Restoring is copying the file back; the docs say so. The backup is as sensitive as the database (sealed content, clear control columns) and is written with the file's own mode.
- **A chain is allowed.** With no fleet, a database several releases behind may be migrated in one command through the intermediate releases' migrations the binary carries, one release at a time inside one run (each release's steps in its own transaction), so a user is not made to install v1.1 to reach v1.3 (§15, M-D4). The Postgres rule is adjacent releases only, since there a live fleet may sit between; a Postgres operator with a stopped fleet gets the same chain with `--offline`, which `migrate` accepts only after it has seen no node in the reflection and no other connection holding the lock.
- **SQLite's DDL.** `ALTER TABLE` can add a column, rename and (3.35 and later) drop one, but not change a type or a constraint; such a change is the table rebuild (create the new table, copy, drop, rename, rebuild the indexes), in one transaction with `PRAGMA foreign_keys` handled by the runner. The runner provides the rebuild as a helper step and the shape check (proof 2) is what tells whether it was done right. The `modernc.org/sqlite` version the node links decides which statements are available; the linter fails a statement the linked version lacks.

## 9. Archives and the other stored formats

**Archive files keep their own version and the reader reads back to the baseline.** `archive.Version` is separate from the schema's: an archive is a session's whole history in a sealed file in the ArtifactStore, outlives any database migration, and may be kept for years (a session ends closed, then archived, then purged, "always explicit"). Today the reader reads one version and a mismatch is `conflict.archive_outdated`, "purge the session". That is not a production answer: it asks an operator to destroy a customer's history because the node was upgraded.

Recommended (§15, M-D6): **the reader of version N reads every version from the baseline's** by a chain of pure line upgraders, one function per bump (`upgrade(v, line) line`: version 25's adds a member, 26's renames one), applied to each JSON line as it is read, so the engine above the reader sees the current shape. The alternative, N reads N-1 only, forces an operator to rewrite an archive every release in a window of their own, which is a data step on sealed files (decrypt, rewrite, seal, a new digest name) for no gain. A chain's cost is one small function and one golden file per bump: `archive/testdata/golden-v<N>.jsonl` is kept forever once released, and a test reads each and compares it with the current shape. A version older than the baseline's is refused as today (`archive_outdated`), which is the one place the old rule's refusal survives, for archives written before the first production release.

**The writer and skew.** A new archive version must not be written while a node of the previous release might read it. The writer writes `min(binary's version, state.archive_write_version)`, where `arbor_migration_state.archive_write_version` is raised by the **contract** migration of the release that follows the bump (when no node older than the bump can exist): a release that bumps the format ships the reader at once and the writer one release later. A test pairs a writer of N with a reader of N-1's chain.

**What else carries a format**, and its rule:

| stored thing | version | rule |
|---|---|---|
| the sealed form `enc1.<alg>.<keyid>.…` | the `enc<n>` prefix, the algorithm letter, the key id | a reader reads every `enc<n>` it ever wrote; a new form is added beside, never over. Changing a value's form is `recrypt`, not a migration |
| ArtifactStore objects and the `art_<digest>` refs | the sealed form; the ref's digest key generation | as above |
| the ephemeral store (Redis: streams, caches, the reflection) | none: no durable data (a node drains it; `--trace-retention` ages the rest) | a binary that changes a key's layout changes its name (a prefix with the schema release) and ignores the old; nothing is migrated. Skew between R and R+1 on one Redis is handled by the reflection's `schema_release` and the same one-release rule |
| JSON documents in columns (§2) | by shape, per document | §3: add a member; a rename or retype is expand, data, contract |
| the settings documents and the bundle's manifest | the SDK's and the catalog's own versions (`apps/quality/package.json`'s pin test is the one example of a tie to the SDK) | additive; a removed key is refused by the walk (`TestTheConfigurationWalks`) and migrated by a data step on the catalog |
| an app's actor state | the app's, not Arbor's | out of scope (§13) |

## 10. The planes and the modules

**Each store owns its migrations**, in its own package, with its own tests and its own version. The catalog, the directory and the secret plane are planes beside the kernel (CLAUDE.md); each module has its own store with its own tables and "no module imports another". The root orders and runs them; no store knows another's version.

- **The root's list** is `schemaStores()` extended: each entry gains `migrations func() []domain.Migration`. It is the one list `migrate`, the node's check and the CI proofs read, so a store that is missing from it fails `TestEveryStoreSchemaIsChecked` as today.
- **Order of application: secrets first, then the kernel, then catalog, directory, and the modules in the list's order.** The secret plane goes first because a data step that seals needs the key source and the keys live there; nothing else is ordered by a dependency, since no store's tables reference another's (no foreign keys across stores). A migration may declare `Requires: {"secrets": 3}`, which the runner checks before it runs (a data step that reads another store's rows, say); the declaration is rare and the linter requires a reason.
- **A module's migration touches only that module's tables.** A module's migrations live beside its store's `Schema()` (`module/memory/store/postgres/`, …), embedded there, and import `domain` only (CLAUDE.md's import rules): the type lives in `domain` for that reason, and a boundaries test (`internal/boundaries`) fails a migration package that imports more.
- **A module absent from an app's `uses` still has its tables**: the stores are the node's, created by the root whether or not an app uses the module, and migrated with the rest.
- **The in-memory stores and the memory-backed tests** have no versions. The contract suites run against the head.
- **Postgres's one database, many stores**: all stores' tables live in one database on one handle, but a migration of one store is a transaction of that store only. A failure between two stores leaves the first applied and recorded (its version row says so) and the second not; the next `migrate` continues, and a node refuses until all are at their versions. The release is the unit an operator thinks in, and `--plan` lists every step of every store of it.

## 11. The release gate

A tag that carries a schema change publishes only if the upgrade works. `release.yml`'s `integration` job (ci.yml's) gains a `migrations` job, and `build` needs it:

1. **`schema.lock` is consistent**: every migration in the tree is in it, with its checksum; every migration of the previous tag's lock is unchanged; the release's name is written (`v1.3.0`) into the entries the tag introduces, by a script that fails a tag whose lock still says `unreleased`.
2. **The upgrade rehearsal**: a database bootstrapped by the **previous tag's** binary (built from its tag, or its release asset), seeded, migrated by this tag's `arbor admin migrate` (plan, then apply), and compared with a database bootstrapped by this tag: equal shape (proof 2 of §4 on the whole database, both drivers), consistency checker clean, the skew test run on it.
3. **Golden shapes** for the release's versions exist and match (§4.1), and `archive/testdata/golden-v<N>.jsonl` is present for the archive version it writes.
4. The same job proves the tag's binary refuses a database one release behind with `schema_behind` and one release ahead with `schema_ahead`, by exit code.

Nothing in the build, sign or publish jobs changes. A tag without a schema change runs the same job and finds nothing to apply.

## 12. When the old rule ends

CLAUDE.md's "No backwards compatibility" section says its rule ends with the first production release's migration path. The proposal (§15, M-D7): **the rule ends in the pull request that cuts the baseline, which is the pull request that makes the first production tag** (the stability milestone's tag, `docs/roadmap.md`), and not before.

- **Before the baseline** (waves M1 to M7), the machinery is built and proved on a *synthetic history*: test-only stores with a made-up version 1 and migrations 2 and 3, so every proof of §4 and §6 runs against something that changes, while the real stores have none. Real schema changes of that period still follow the old rule (created fresh, the database deleted), so no migration is written for a schema nobody has in production. A play node is recreated at the baseline, once more.
- **At the baseline** (M8): each store's current `Schema()` becomes version 1 (`baseline`), the first `schema/shapes/*-v1.json` are written, `arbor_migration` rows are written by bootstrap, `schema_check.go`'s refusals become §5's table (`schema_outdated` is renamed `schema_drift`, `procedures_outdated` removed, both everywhere in the same change: console, CLI, docs, tests; CLAUDE.md's alias rule still holds for the wire), `archive`'s baseline version is the one then current, and **a database older than the baseline is refused** (`schema_unversioned`) as it is today: there are no production databases to bring over.
- **After the baseline** every change to a stored shape ships a migration, and CI refuses one that does not (§4.2).

CLAUDE.md after: the section **"No backwards compatibility"** is replaced by **"Schema changes and migrations"**, which keeps what survives and states the new rules:

- Kept: no legacy aliases for a renamed wire field, error code, flag or route; the API is versioned at `/v1`; an unreleased shape (never in a tagged release) may be changed in place until the first tag that contains it.
- Changed: a stored shape released in a tag is changed by a migration, never by editing `Schema()` alone; the bootstrap and migrations agree (proof, §4); a node never applies one; `arbor admin migrate` is the one command; one schema release at a time on a fleet; expand then contract; a reader may tolerate the previous release's shape only where a migration names it, and removes it in the next; no `ALTER` outside a migration file; no edit of a released migration.
- Removed: "no migrations of old rows, no backfills, no `ALTER TABLE`", "no tests that prove an old database opens" (replaced by §4's proofs), the pre-production `schema_check.go` paragraph (rewritten around §5), and the "first production release must ship a migration path" sentence (done). The security exception of 2026-12-17 (a boot warning about retired fleet keys) stays.
- The "Landing a change" section gains one line for the schema's pull request: the `CODEOWNERS` review, the dispatched integration and the migrated-database grid.

The roadmap's P3 row ("The first production release's migration path") closes with M8; the P3 deferred row ("Migrations between releases (`migrate(state)`…) and session upgrade") stays deferred (§13).

## 13. What is left out

- **An app's own state** (`migrate(state)` as a linear chain at the next claim) and **session upgrade** (re-pinning a live session to a newer revision): the roadmap's P3 deferred row. They are about application code, not Arbor's schema, and use none of this machinery.
- **Down migrations** (§15, M-D3), a **zero-downtime guarantee for every change** (a change that needs a table rebuild on a very large Postgres table is an operator's maintenance window, and the linter says so), and **automatic rollback** of a failed release.
- **Multi-database fleets and per-tenant schemas.** The partition is a unit of scale and of placement (`docs/2026-11-07-design-placement.md`), not a database; one database per placement is a deployment, migrated by running `migrate` on each, and a fleet-wide orchestration of that is the hosting product's, not Arbor's.
- **A migration service inside the node** or an operator console button. The CLI is the entry point; the console may show the versions from the reflection.
- **Migrating the catalog's contents** (bundles and releases an app published). A release never changes (CLAUDE.md); an embedded app is republished at boot.
- **Changing keys, algorithms, or the digest key** (recrypt's).
- **A schema browser, an ORM or generated models.**

## 14. Waves

Each wave is a pull request with its own proofs, small enough to review alone. M1 to M7 touch no real store's schema, so they land on `main` without a database change, and each runs the unit suite plus the integration job on its head (dispatched).

**M1. The runner and the version table.** `domain.Migration` and the codes' constructors (`schema_behind`, `schema_ahead`, `schema_unversioned`, `schema_diverged`, `migrate_running`), `arbor_migration` and `arbor_migration_state`, the runner in the root (transactional and non-transactional steps, timeouts, checksum, the Postgres advisory lock, the SQLite node lock), `Migrate` rewritten over it for Postgres and SQLite (the 001/002 files apply as the baseline's bootstrap, unchanged). *Red first:* the synthetic store (version 1, migrations 2 and 3, both drivers) and proofs 7 and the checksum and lock refusals; `--plan` prints and writes nothing.

**M2. The entry point.** `checkSchema` reads `arbor_migration` first and answers §5's table, shape comparison second (and the subset check for an ahead database); `arbor admin migrate --plan|--check|--store`; the reflection and `healthz` show versions. *Red first:* a node refuses a synthetic database one behind (names the command), one ahead past the floor (names the release), one unversioned, one with a changed checksum; accepts one ahead within the floor; every refusal's exit code and `--json` envelope.

**M3. The stores export migrations.** `Migrations()` beside `Schema()` for all eleven stores (empty), `schemaStores()` extended, the order of §10, the bootstrap writes version rows, boundaries tests for the import rule and for a store missing from the list. `schema.lock` and `CODEOWNERS`. *Red first:* `TestEveryStoreSchemaIsChecked` and a new `TestEveryStoreHasMigrations` fail on a store without the export.

**M4. The CI proofs.** `migratetest` (shape documents, golden shapes and `ARBOR_WRITE_SHAPES`, proof 2 including the base-versus-pull-request comparison, the linter with its allow lines and `schema/large-tables.txt`, the sealed-column rule from `domain.SealedTable`, the immutability check against the previous lock); the fixture seed, proof 4 and 6 over the synthetic history; `ARBOR_SURVEY_DB=migrated` in `scripts/plan-survey.sh` and the nightly. *Red first:* a deliberately wrong migration (an index forgotten; a `DROP COLUMN` in an expand; a sealed column read; an edited released migration) fails each proof.

**M5. Operator surface, SQLite and the backup.** The pre-migrate backup (`sqlite.Backup`), `--no-backup --yes`, the space check, the table-rebuild helper, `migrate` against a running node refused, `arbor dev watch`'s own migration, the Postgres runbook (`docs/upgrading.md`: backup, plan, apply, roll, contract). *Red first:* a SQLite database migrated twice in a row, interrupted at a step (the kill proof) and restored from its backup byte-equal.

**M6. Skew and the floor.** Kinds and floors, schema releases in `schema.lock`, adjacency (`migrate` refuses to cross two releases on Postgres; the SQLite chain; `--offline`), the nodes' reflection check before a contract (`conflict.migrate_nodes_behind`), a running node's re-check and drain, the routine rules (retained list, signature check when ahead), the archive write version. `tests/skew`: previous-tag node and tree node on one Postgres. *Red first:* a synthetic contract migration is refused while a node of the older release is registered; an old node drains when the floor rises; the old node's inserts work around an expanded table.

**M7. Data steps and the archive chain.** `Data` steps through the key source (`conflict.migrate_needs_keys`), the resumable cursor in the secret plane, the compare-and-set writes, the sealed-fixture proof (digests and key versions unchanged, `recrypt status` equal); the archive line upgraders and golden files per released version, `archive_outdated` kept only for a version below the baseline's. *Red first:* a data step on a sealed table without keys is refused; killed mid-batch it resumes and ends with the same rows; an archive written at N-1 imports by the current reader.

**M8. The cut.** The baseline: every store's version 1, the first shapes and `archive` golden, the codes renamed (`schema_outdated` to `schema_drift`, `procedures_outdated` removed), `release.yml`'s `migrations` job (§11), `docs/upgrading.md` and `docs/model.md`'s deployment section, `CLAUDE.md`'s rewritten section (§12), the roadmap row closed. Lands in the pull request that precedes the first production tag, with the coordinator's word and a dispatched integration run, the migrated-database grid and a release-candidate rehearsal against the previous tag. *Red first:* the release job fails a tree whose `schema.lock` has an `unreleased` entry, and one whose rehearsal database differs from a bootstrap.

## 15. Decisions (accepted by the owner 2026-12-29: every recommendation below)

- **M-D1. The unit of a version.** (a) One per store, with a schema release per tag and a compatibility floor in the database; (b) one number per binary. *Recommended: (a)*: the stores already own their tables and no step spans two of them; one shared history would put every change in one merge-conflict queue.
- **M-D2. The runner.** (a) Our own, about 300 lines over `database/sql` and pgx; (b) golang-migrate or goose under a wrapper. *Recommended: (a)*: no library gives per-store versions, a floor, Go steps with the key source or the shape comparison, and its one version row would be ours to work around.
- **M-D3. Reversible migrations.** (a) Up only, the undo being the previous binary (expand/contract) or a backup; (b) a `down` for each. *Recommended: (a)*: a down no test of a populated database runs is a trap.
- **M-D4. Skipping releases.** (a) One schema release at a time everywhere; (b) one at a time on Postgres, a chain in one run on SQLite (and `--offline` on a stopped Postgres fleet). *Recommended: (b)*: the skew rule protects a live fleet, and a single-node user should not install every intermediate release.
- **M-D5. When SQLite migrates.** (a) By `arbor admin migrate` only, with an automatic backup, `arbor dev watch` excepted; (b) also at open behind `--migrate-on-start` for single-node. *Recommended: (a)*: a surprise migration at open is the failure the 2026-12-15 ruling avoids, and a flag can follow if users ask.
- **M-D6. Archive compatibility.** (a) The reader reads every version since the baseline through a chain of line upgraders; (b) the current and the previous version only. *Recommended: (a)*: an archive is the longest-lived thing Arbor stores, and (b) turns each release into an archive rewrite.
- **M-D7. Where the old rule ends.** (a) With the pull request that cuts the baseline and makes the first production tag; (b) at M3's merge, so real schema changes after it already need migrations; (c) at a release candidate before the tag. *Recommended: (a)*: until a database exists that must be kept, a migration protects nothing; M1 to M7 are proved on the synthetic history. (c) is the safe variant if the owner wants one rehearsal on a real baseline first.
- **M-D8. Data steps over sealed content.** (a) Allowed as Go steps through the key source, rare, each reviewed, SQL steps barred from reading sealed columns; (b) barred altogether: sealed data is changed only by readers that tolerate two shapes and by `recrypt`. *Recommended: (a)*: (b) is the aim and nearly always sufficient, but a rule that has no exit gets broken by an ad hoc script.
