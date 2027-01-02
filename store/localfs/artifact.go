// Package localfs implements domain.ArtifactStore on a local directory:
// {root}/{session}/{ref} holds the bytes and {root}/{session}/{ref}.json the
// metadata. It is the local stand-in for the S3 implementation.
package localfs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ArtifactStore stores artifacts under Root.
type ArtifactStore struct {
	root string
	ids  domain.IDGen // names a write's temp file
	mu   sync.Mutex
}

// NewArtifactStore creates root if needed; ids names the temp file each
// write goes through before its rename (CLAUDE.md: ids are injected).
func NewArtifactStore(root string, ids domain.IDGen) (*ArtifactStore, error) {
	if ids == nil {
		return nil, domain.Invalid("an artifact store needs an id generator", domain.FieldDetail("ids", "required", "a domain.IDGen"))
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, domain.Internal("create artifact root", err)
	}
	return &ArtifactStore{root: root, ids: ids}, nil
}

var _ domain.ArtifactStore = (*ArtifactStore)(nil)

// Root is the directory the store keeps its files under; the node's
// storage gauge walks it (telemetry.MetricNodeStorage).
func (s *ArtifactStore) Root() string { return s.root }

// safe rejects path separators and traversal in ids so a session id or ref
// can never escape root.
func safe(s string) error {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `/\`) {
		return domain.Invalid("invalid identifier", domain.FieldDetail("id", "format", s))
	}
	return nil
}

func (s *ArtifactStore) dir(sessionID string) string { return filepath.Join(s.root, sessionID) }

func (s *ArtifactStore) paths(sessionID, ref string) (data, meta string) {
	d := s.dir(sessionID)
	return filepath.Join(d, ref), filepath.Join(d, ref+".json")
}

func (s *ArtifactStore) Put(ctx context.Context, sessionID, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	if err := domain.ValidateArtifactPut(sessionID, mime, data); err != nil {
		return domain.Artifact{}, err
	}
	return s.put(ctx, domain.Artifact{Ref: domain.ArtifactRef(data), SessionID: sessionID, Mime: mime, Bytes: int64(len(data)), CreatedBy: createdBy, CreatedAt: now}, data)
}

// PutNamed is domain.ArtifactStore.PutNamed.
func (s *ArtifactStore) PutNamed(ctx context.Context, a domain.Artifact, data []byte) (domain.Artifact, error) {
	if err := domain.ValidateArtifactNamed(a, data); err != nil {
		return domain.Artifact{}, err
	}
	if a.Bytes == 0 {
		a.Bytes = int64(len(data))
	}
	if err := errors.Join(safe(a.SessionID), safe(a.Ref)); err != nil {
		return domain.Artifact{}, domain.Invalid("invalid identifier", domain.FieldDetail("ref", "format", a.SessionID+"/"+a.Ref))
	}
	return s.put(ctx, a, data)
}

func (s *ArtifactStore) put(_ context.Context, a domain.Artifact, data []byte) (domain.Artifact, error) {
	sessionID, ref := a.SessionID, a.Ref
	if err := safe(sessionID); err != nil {
		return domain.Artifact{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, err := s.readMeta(sessionID, ref); err == nil {
		return a, nil
	}
	if err := os.MkdirAll(s.dir(sessionID), 0o755); err != nil {
		return domain.Artifact{}, domain.Unavailable("create session dir", err)
	}
	dataPath, _ := s.paths(sessionID, ref)
	if err := s.writeAtomic(dataPath, data); err != nil {
		return domain.Artifact{}, err
	}
	if err := s.writeMeta(a); err != nil {
		return domain.Artifact{}, err
	}
	return a, nil
}

// GetRange is domain.ArtifactStore.GetRange: the file is read at the
// range, never whole.
func (s *ArtifactStore) GetRange(_ context.Context, sessionID, ref string, off, n int64) (domain.ArtifactRange, error) {
	if err := domain.ValidateArtifactRange(off, n); err != nil {
		return domain.ArtifactRange{}, err
	}
	if err := errors.Join(safe(sessionID), safe(ref)); err != nil {
		return domain.ArtifactRange{}, domain.NotFound("artifact", sessionID+"/"+ref)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.readMeta(sessionID, ref)
	if err != nil {
		return domain.ArtifactRange{}, err
	}
	dataPath, _ := s.paths(sessionID, ref)
	f, err := os.Open(dataPath)
	if err != nil {
		return domain.ArtifactRange{}, domain.Unavailable("read artifact", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return domain.ArtifactRange{}, domain.Unavailable("read artifact", err)
	}
	out := domain.ArtifactRange{Artifact: a, Total: st.Size()}
	if off >= st.Size() || n == 0 {
		return out, nil
	}
	if left := st.Size() - off; n > left {
		n = left
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, off); err != nil {
		return domain.ArtifactRange{}, domain.Unavailable("read artifact", err)
	}
	out.Data = buf
	return out, nil
}

func (s *ArtifactStore) Get(_ context.Context, sessionID, ref string) (domain.Artifact, []byte, error) {
	if err := errors.Join(safe(sessionID), safe(ref)); err != nil {
		return domain.Artifact{}, nil, domain.NotFound("artifact", sessionID+"/"+ref)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.readMeta(sessionID, ref)
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	dataPath, _ := s.paths(sessionID, ref)
	b, err := os.ReadFile(dataPath)
	if err != nil {
		return domain.Artifact{}, nil, domain.Unavailable("read artifact", err)
	}
	return a, b, nil
}

// Copy is domain.ArtifactStore.Copy: the bytes then the record, last, as a
// Put's is.
func (s *ArtifactStore) Copy(ctx context.Context, from, to, ref string) error {
	if err := domain.ValidateArtifactCopy(from, to); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("artifact copy canceled", err)
	}
	if err := errors.Join(safe(from), safe(to), safe(ref)); err != nil {
		return domain.NotFound("artifact", from+"/"+ref)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src, err := s.readMeta(from, ref)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir(to), 0o755); err != nil {
		return domain.Unavailable("create session dir", err)
	}
	srcData, _ := s.paths(from, ref)
	dstData, _ := s.paths(to, ref)
	b, err := os.ReadFile(srcData)
	if err != nil {
		return domain.Unavailable("read artifact", err)
	}
	if err := s.writeAtomic(dstData, b); err != nil {
		return err
	}
	src.SessionID = to
	return s.writeMeta(src)
}

func (s *ArtifactStore) Stat(_ context.Context, sessionID, ref string) (domain.Artifact, error) {
	if err := errors.Join(safe(sessionID), safe(ref)); err != nil {
		return domain.Artifact{}, domain.NotFound("artifact", sessionID+"/"+ref)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readMeta(sessionID, ref)
}

func (s *ArtifactStore) SetDescription(_ context.Context, sessionID, ref, description string) error {
	if err := errors.Join(safe(sessionID), safe(ref)); err != nil {
		return domain.NotFound("artifact", sessionID+"/"+ref)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.readMeta(sessionID, ref)
	if err != nil {
		return err
	}
	a.Description = description
	return s.writeMeta(a)
}

// Offer is domain.ArtifactStore.Offer: the record is rewritten whole by a
// rename, so a reader sees it offered or not, and the bytes are not touched.
func (s *ArtifactStore) Offer(ctx context.Context, sessionID, ref string) error {
	if err := domain.ValidateArtifactOffer(sessionID, ref); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("artifact offer canceled", err)
	}
	if err := errors.Join(safe(sessionID), safe(ref)); err != nil {
		return domain.NotFound("artifact", sessionID+"/"+ref)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.readMeta(sessionID, ref)
	if err != nil {
		return err
	}
	if a.Offered {
		return nil
	}
	a.Offered = true
	return s.writeMeta(a)
}

func (s *ArtifactStore) List(_ context.Context, sessionID string) ([]domain.Artifact, error) {
	if err := safe(sessionID); err != nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Unavailable("list artifacts", err)
	}
	var out []domain.Artifact
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		a, err := s.readMeta(sessionID, strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].Ref < out[j].Ref
	})
	return out, nil
}

func (s *ArtifactStore) Delete(_ context.Context, sessionID, ref string) (bool, error) {
	if safe(sessionID) != nil || safe(ref) != nil {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, meta := s.paths(sessionID, ref)
	if _, err := os.Stat(meta); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	for _, p := range []string{data, meta} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, domain.Unavailable("delete artifact", err)
		}
	}
	return true, nil
}

func (s *ArtifactStore) DeleteSession(_ context.Context, sessionID string) (int, error) {
	if err := safe(sessionID); err != nil {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, domain.Unavailable("list artifacts", err)
	}
	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			n++
		}
	}
	if err := os.RemoveAll(s.dir(sessionID)); err != nil {
		return 0, domain.Unavailable("delete session artifacts", err)
	}
	return n, nil
}

func (s *ArtifactStore) readMeta(sessionID, ref string) (domain.Artifact, error) {
	_, metaPath := s.paths(sessionID, ref)
	b, err := os.ReadFile(metaPath)
	if errors.Is(err, os.ErrNotExist) {
		return domain.Artifact{}, domain.NotFound("artifact", sessionID+"/"+ref)
	}
	if err != nil {
		return domain.Artifact{}, domain.Unavailable("read artifact metadata", err)
	}
	var a domain.Artifact
	if err := json.Unmarshal(b, &a); err != nil {
		return domain.Artifact{}, domain.Internal("decode artifact metadata", err)
	}
	return a, nil
}

func (s *ArtifactStore) writeMeta(a domain.Artifact) error {
	_, metaPath := s.paths(a.SessionID, a.Ref)
	b, err := json.Marshal(a)
	if err != nil {
		return domain.Internal("encode artifact metadata", err)
	}
	return s.writeAtomic(metaPath, b)
}

// writeAtomic writes via a temp file and rename so readers never see a
// partial file.
func (s *ArtifactStore) writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp-" + s.ids.NewID()
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return domain.Unavailable("write artifact", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return domain.Unavailable("commit artifact", err)
	}
	return nil
}

// Rewrite is domain.ArtifactRewriter: the file is replaced by a rename, so a
// reader sees the old bytes or the new.
func (s *ArtifactStore) Rewrite(_ context.Context, sessionID, ref string, data []byte) error {
	if err := errors.Join(safe(sessionID), safe(ref)); err != nil {
		return domain.NotFound("artifact", sessionID+"/"+ref)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.readMeta(sessionID, ref); err != nil {
		return err
	}
	dataPath, _ := s.paths(sessionID, ref)
	return s.writeAtomic(dataPath, data)
}
