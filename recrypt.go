package arbor

import (
	"context"
	"time"

	contentartifact "github.com/loaapp/arbor/content/artifact"
	"github.com/loaapp/arbor/content/recrypt"
	"github.com/loaapp/arbor/content/recrypt/sqlplane"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/secrets"
)

// The recrypt command's wiring (docs/2026-12-26-design-content-encryption.md
// wave C10): the engine over the node's key source, with a plane for the
// kernel's rows, one for the blob store and one for each module that keeps
// sealed values, its jobs in the secret plane's node records.

// jobRegister is the secret plane's node records as the engine's register of
// jobs: a put at a version has one winner, which is the lease.
type jobRegister struct{ plane *secrets.Plane }

func (r jobRegister) Get(ctx context.Context, name string) (string, int, bool, error) {
	v, ver, err := r.plane.NodeValue(ctx, name)
	if domain.HasCode(err, domain.CodeSecretNotFound) {
		return "", 0, false, nil
	}
	return v, ver, err == nil, err
}

func (r jobRegister) Put(ctx context.Context, name, value string, version int) error {
	_, err := r.plane.NodePutIf(ctx, name, value, "recrypt", version)
	if domain.HasCode(err, secrets.CodeVersion) {
		return domain.New(domain.CodeRecryptRunning, "another call of the recrypt changed the job").WithRetryable(true)
	}
	return err
}

func (r jobRegister) Delete(ctx context.Context, name string) error {
	_, err := r.plane.NodeDelete(ctx, name)
	return err
}

// sqlConner is a store that hands out its database as the recrypt walks it
// (store/sqlite, store/postgres).
type sqlConner interface{ SQLConn() domain.SQLConn }

// refusedRecrypt is the recrypt of a node that cannot make one: it holds
// nothing sealed at rest, or keeps its rows where the recrypt cannot walk
// them.
type refusedRecrypt struct{ why string }

func (r refusedRecrypt) err() error {
	return domain.New(domain.CodeRecryptStore, r.why).WithRetryable(false)
}

func (r refusedRecrypt) Do(context.Context, domain.RecryptCmd) (domain.RecryptAnswer, error) {
	return domain.RecryptAnswer{}, r.err()
}

func (r refusedRecrypt) Status(context.Context, domain.RecryptScope) (domain.RecryptStatus, error) {
	return domain.RecryptStatus{}, r.err()
}

func (r refusedRecrypt) Retire(context.Context, domain.RetireCmd) error { return r.err() }

// buildRecrypt is the node's recrypter.
func buildRecrypt(cfg Config, content contentPlan, raw any, sealedBlobs *contentartifact.Store, secretPlane *secrets.Plane, registry *module.Registry, clock domain.Clock) domain.Recrypter {
	switch {
	case !content.sealed:
		return refusedRecrypt{"this node seals no content, so there is nothing to recrypt"}
	case content.source == nil:
		return refusedRecrypt{"this node's content cipher was given whole (WithContentCipher): the recrypt makes keys through a key source it does not have"}
	}
	conner, ok := raw.(sqlConner)
	if !ok {
		return refusedRecrypt{"this node keeps its rows in memory: the recrypt walks a SQL database"}
	}
	conn := conner.SQLConn()
	planes := []domain.RecryptPlane{sqlplane.New("kernel", conn, sqlplane.KernelTables(), append(sqlplane.KernelLedgerBlobs(), sqlplane.KernelForms()...)...)}
	if sealedBlobs != nil {
		blobs, err := sealedBlobs.Recrypt(func(ctx context.Context, scope domain.ScopeKey) ([]string, error) {
			return sqlplane.SessionIDs(ctx, conn, scope)
		})
		if err != nil {
			return refusedRecrypt{err.Error()}
		}
		planes = append(planes, blobs)
	}
	for _, name := range registry.Names() {
		m, _ := registry.Get(name)
		if r, ok := m.(domain.ModuleRecrypt); ok {
			var forms []sqlplane.Unit
			if f, ok := m.(domain.ModuleRecryptForms); ok {
				for _, t := range f.RecryptForms() {
					forms = append(forms, sqlplane.Forms(t))
				}
			}
			planes = append(planes, sqlplane.New(name, conn, r.RecryptTables(), forms...))
		}
	}
	settle := content.keyTTL
	if settle <= 0 {
		settle = time.Minute
	}
	return &recrypt.Engine{Jobs: jobRegister{secretPlane}, Source: content.source, Cipher: content.cipher, Planes: planes,
		Clock: clock, Node: cfg.NodeID, Settle: settle + time.Second, Forget: content.forget}
}
