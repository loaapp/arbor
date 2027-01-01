// Package migrated holds the Postgres store's tests of the migration runner
// and of a database it made (the runner's backend contract, its lock and
// limits, the kernel contract suite on a migrated database, the migrate
// routine's refusals), and nothing else: it has no code, only tests (build
// tag integration). They are apart from the store's own package so the
// integration packages run side by side, each well inside the per-package
// timeout; the helpers they share with store/postgres are store/integtest's.
package migrated
