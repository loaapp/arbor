# Golden shapes

One document per store, driver and version, `<store>-<driver>-v<N>.json`: the
shape of a database made of that store's history up to version N (tables,
indexes, views, definitions: `domain/migratetest.Shape`). Proof 1 of
`docs/2026-12-29-design-migrations.md` §4 fails when a database of version N
differs from its file; proof 2 fails when the last version differs from what
the head DDL makes.

A file is added with the migration that makes its version, and moves only with
it; a released version's file never changes (CI compares against the branch a
pull request goes to: `scripts/migrations-against-base.sh`).

Until wave M8 cuts the baselines this directory holds no file: a store's
version 1 is a marker, its shape is the head DDL's, and version 2 is the first
migration a store gets. To write the files a new migration needs:

    ARBOR_WRITE_SHAPES=1 go test -run TestMigrationsEqualBootstrap .
    ARBOR_WRITE_SHAPES=1 go test -tags integration -run TestMigrationsEqualBootstrapPostgres .

The Postgres documents are what the pinned Postgres 17 (the embedded server
the integration tests start) reads; review their diff as you would the SQL's.
