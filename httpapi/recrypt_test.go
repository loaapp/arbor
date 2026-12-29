package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

type recryptFake struct {
	runs    []domain.RecryptCmd
	scopes  []domain.RecryptScope
	retires []domain.RetireCmd
	err     error
}

func (f *recryptFake) Do(_ context.Context, cmd domain.RecryptCmd) (domain.RecryptAnswer, error) {
	f.runs = append(f.runs, cmd)
	return domain.RecryptAnswer{Scope: domain.RecryptScope{App: cmd.App, Partition: cmd.Partition}, Phase: domain.RecryptPhaseConvert, Read: 3, Changed: 2}, f.err
}

func (f *recryptFake) Status(_ context.Context, s domain.RecryptScope) (domain.RecryptStatus, error) {
	f.scopes = append(f.scopes, s)
	return domain.RecryptStatus{Scope: s, Keys: domain.RecryptPlan{Version: 2, Digest: 1}, Held: domain.RecryptHolds{Versions: map[int]int64{2: 5}}}, f.err
}

func (f *recryptFake) Retire(_ context.Context, cmd domain.RetireCmd) error {
	f.retires = append(f.retires, cmd)
	return f.err
}

// The recrypt routes: the run and the retirement are an operator's writes
// (admin:write), the status a read (admin:read); the body and the query are
// shape only, the engine decides the rest, and what it refuses crosses as its
// own code.
func TestRecryptRoutes(t *testing.T) {
	e := newEnv(t)
	fake := &recryptFake{}
	e.deps.Recrypt = fake
	h := e.handler()
	writer := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	reader := e.token(t, "viewer", domain.AudienceEmployee, domain.ScopeAdminRead)
	customer := e.token(t, "cust", domain.AudienceCustomer, domain.ScopeSessionsRead)

	rec := do(t, h, http.MethodPost, "/v1/admin/recrypt", map[string]any{"app": "care", "partition": "acme", "rotate": true, "budget": 40}, bearer(writer))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "convert", decode(t, rec)["phase"])
	assert.Equal(t, []domain.RecryptCmd{{App: "care", Partition: "acme", Rotate: true, Budget: 40}}, fake.runs)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/recrypt", map[string]any{"nonsense": 1}, bearer(writer)), http.StatusBadRequest)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/recrypt", map[string]any{"app": "care"}, bearer(reader)), http.StatusForbidden)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/recrypt", map[string]any{"app": "care"}), http.StatusUnauthorized)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/recrypt", map[string]any{"app": "care"}, bearer(customer)), http.StatusForbidden)

	rec = do(t, h, http.MethodGet, "/v1/admin/recrypt?app=care&partition=acme", nil, bearer(reader))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []domain.RecryptScope{{App: "care", Partition: "acme"}}, fake.scopes)
	assert.Equal(t, map[string]any{"2": float64(5)}, decode(t, rec)["held"].(map[string]any)["versions"])
	decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/recrypt?app=care", nil), http.StatusUnauthorized)

	rec = do(t, h, http.MethodPost, "/v1/admin/recrypt/retire", map[string]any{"app": "care", "version": 1}, bearer(writer))
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, []domain.RetireCmd{{App: "care", Version: 1}}, fake.retires)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/recrypt/retire", map[string]any{"app": "care", "version": 1}, bearer(reader)), http.StatusForbidden)

	fake.err = domain.Conflict(domain.CodeRecryptRunning, "running").WithRetryable(true)
	env := decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/recrypt", map[string]any{"app": "care"}, bearer(writer)), http.StatusConflict)
	assert.Equal(t, domain.CodeRecryptRunning, env.Code)
	assert.True(t, env.Retryable)

	e.deps.Recrypt = nil
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/recrypt?app=care", nil, bearer(reader)), http.StatusServiceUnavailable)
}
