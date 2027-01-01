package arbor

import (
	"context"
	"io"
	"log/slog"

	contentcipher "github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
)

// The services a migration's data steps run with (docs/2026-12-29-design-
// migrations.md §7): the database as the recrypt walks it, the secret plane's
// node records as the register of their jobs, and, on a database that seals
// its content, the content cipher of the key source the node's own boot makes
// (the root key of --master-key-ref, the secret plane's cipher, the same
// default source). A migration never makes, rotates or replaces a key: the
// source is only read through, so a value is opened under the scope it names
// and sealed under that scope's current version.

// migrateJobRegister is the secret plane's node records as the register of
// the data steps' jobs: a put at a version has one winner, which is the lease.
type migrateJobRegister struct{ plane *secrets.Plane }

func (r migrateJobRegister) Get(ctx context.Context, name string) (string, int, bool, error) {
	v, ver, err := r.plane.NodeValue(ctx, name)
	if domain.HasCode(err, domain.CodeSecretNotFound) {
		return "", 0, false, nil
	}
	return v, ver, err == nil, err
}

func (r migrateJobRegister) Put(ctx context.Context, name, value string, version int) error {
	_, err := r.plane.NodePutIf(ctx, name, value, "migrate", version)
	if domain.HasCode(err, secrets.CodeVersion) {
		return domain.MigrateRunning("another run changed the data step's job " + name)
	}
	return err
}

func (r migrateJobRegister) Delete(ctx context.Context, name string) error {
	_, err := r.plane.NodeDelete(ctx, name)
	return err
}

// backfillServices builds the services of a run's data steps over the
// database it migrates: conn is the database, store the secret plane's store
// on it. It is called once, after the version table is made and before the
// first data step, and it refuses nothing itself: a database that seals and a
// run with no root key answer with a nil Cipher, which the runner refuses
// (conflict.migrate_needs_keys) for a step that names a sealed table.
func (o migrateOptions) backfillServices(cfg Config, conn domain.SQLConn, store secrets.Store) func(ctx context.Context) (domain.BackfillServices, error) {
	return func(ctx context.Context) (domain.BackfillServices, error) {
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		deps := Deps{EnvLookup: o.env}
		if deps.EnvLookup == nil {
			deps.EnvLookup = processEnv
		}
		cipher, err := nodeCipher(ctx, cfg, deps, store, o.clock, logger)
		if err != nil {
			return domain.BackfillServices{}, err
		}
		plane := &secrets.Plane{Store: store, Cipher: cipher, Clock: o.clock, Grace: cfg.SecretGrace}
		svc := domain.BackfillServices{Conn: conn, Register: migrateJobRegister{plane}, Node: cfg.NodeID}
		if svc.Node == "" {
			svc.Node = "migrate"
		}
		mode, _, err := plane.NodeValue(ctx, domain.NodeContentModeName)
		switch {
		case domain.HasCode(err, domain.CodeSecretNotFound):
			return svc, nil // a database no node has opened holds no content
		case err != nil:
			if _, clear := cipher.(domain.IdentityCipher); clear {
				// the record is there and this run has no root key to open it by:
				// the database was written under one, so it seals its content
				svc.Sealed = true
				return svc, nil
			}
			return domain.BackfillServices{}, err
		}
		svc.Sealed = mode == domain.ContentModeSealed
		if src := keySourceOf(cipher); svc.Sealed && src != nil {
			c := contentcipher.New(src, o.clock)
			c.KeyTTL = cfg.ContentKeyTTL
			svc.Cipher = c
		}
		return svc, nil
	}
}
