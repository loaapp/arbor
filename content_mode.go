package arbor

import (
	"context"
	"log/slog"

	contentcipher "github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
)

// contentModeBy is who the content-mode record says wrote it.
const contentModeBy = "node"

// checkContentMode keeps the environment's content mode (docs/2026-12-26-
// design-content-encryption.md §16, "The first boot"): the first node to open
// a database puts the mode it runs in (plain or sealed) as a node record, one
// winner; a node of the other mode refuses to open it, conflict.content_mode,
// naming the database to delete. A sealed database read in the clear (or a
// clear one read as sealed) would fail closed at its first row, and say less.
// Nothing converts one into the other (docs/2026-10-04's rule: delete, never
// migrate). database names the database for the refusal (never a credential).
func checkContentMode(ctx context.Context, plane *secrets.Plane, sealed bool, database string, logger *slog.Logger) error {
	mode := domain.ContentModePlain
	if sealed {
		mode = domain.ContentModeSealed
	}
	has, _, err := plane.NodeValue(ctx, domain.NodeContentModeName)
	switch {
	case err == nil:
		if has != mode {
			return domain.ContentModeMismatch(database, has, mode)
		}
		return nil
	case !domain.HasCode(err, domain.CodeSecretNotFound):
		return err
	}
	if _, err := plane.NodePutIf(ctx, domain.NodeContentModeName, mode, contentModeBy, 0); err != nil {
		if !domain.HasCode(err, secrets.CodeVersion) {
			return err
		}
		// another node put it first: it decides
		has, _, rerr := plane.NodeValue(ctx, domain.NodeContentModeName)
		if rerr != nil {
			return rerr
		}
		if has != mode {
			return domain.ContentModeMismatch(database, has, mode)
		}
		return nil
	}
	logger.InfoContext(ctx, "the environment's content mode is recorded", slog.String("content_mode", mode))
	return nil
}

// sealingCipher is the cipher the node seals content with: the one given
// (WithContentCipher), else the built-in cipher over the key source given
// (WithContentKeySource).
func (d *Deps) sealingCipher(clock domain.Clock) domain.ContentCipher {
	if d.ContentCipher != nil {
		return d.ContentCipher
	}
	return contentcipher.New(d.ContentKeySource, clock)
}

// storeBase is the store a content codec sits over, however many deep: the
// concrete store the modules' own tables are made beside (their stores are
// built on its database handle, never on the codec).
func storeBase(coord domain.CoordinationStore) domain.CoordinationStore {
	for {
		u, ok := coord.(interface {
			Unwrap() domain.CoordinationStore
		})
		if !ok {
			return coord
		}
		coord = u.Unwrap()
	}
}
