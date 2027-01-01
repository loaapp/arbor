// Package sealed holds the Postgres store's tests of the kernel under the
// sealing codec (the contract suite on a sealed store, the sealed blobs, the
// flagged control fields and the commit benchmark), and nothing else: it has
// no code, only tests (build tag integration). They are apart from the
// store's own package so the integration packages run side by side, each well
// inside the per-package timeout; the helpers they share with store/postgres
// are store/integtest's.
package sealed
