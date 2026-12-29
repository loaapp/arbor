package httpapi

import (
	"net/http"

	"github.com/loaapp/arbor/domain"
)

// The recrypt command (docs/2026-12-26-design-content-encryption.md, wave
// C10): the shape of each request is checked here, the rest is the engine's.

// recryptRun is POST /v1/admin/recrypt: one bounded call of a scope's
// recrypt job, started by it or resumed. The body is a domain.RecryptCmd
// {app, partition?, rotate?, replace_digest_key?, budget?}; the answer says
// where the job stands (done, or the phase and the time a settle ends).
func (s *Server) recryptRun(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.Recrypt == nil {
		return domain.New(domain.CodeRecryptStore, "this node cannot recrypt")
	}
	var cmd domain.RecryptCmd
	if err := decodeJSON(w, r, &cmd, false); err != nil {
		return err
	}
	res, err := s.deps.Recrypt.Do(r.Context(), cmd)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// recryptStatus is GET /v1/admin/recrypt?app=&partition=: the scope's job
// and what it holds at rest by key version and digest generation. It reads
// the scope's content to count it, and changes nothing.
func (s *Server) recryptStatus(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.Recrypt == nil {
		return domain.New(domain.CodeRecryptStore, "this node cannot recrypt")
	}
	q := r.URL.Query()
	res, err := s.deps.Recrypt.Status(r.Context(), domain.RecryptScope{App: q.Get("app"), Partition: q.Get("partition")})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// recryptRetire is POST /v1/admin/recrypt/retire: a key version or a digest
// generation destroyed, once nothing at rest names it. The body is a
// domain.RetireCmd {app, partition?, version | digest}.
func (s *Server) recryptRetire(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.Recrypt == nil {
		return domain.New(domain.CodeRecryptStore, "this node cannot recrypt")
	}
	var cmd domain.RetireCmd
	if err := decodeJSON(w, r, &cmd, false); err != nil {
		return err
	}
	if err := s.deps.Recrypt.Retire(r.Context(), cmd); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
