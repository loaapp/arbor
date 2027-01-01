package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/artifact"
	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

type oneSession struct{ s domain.Session }

func (o oneSession) GetSession(context.Context, string) (domain.Session, error) { return o.s, nil }

// An upload is sealed under the partition's key unless the app's
// uploads.seal_under says the uploader's own; a participant's erase then
// makes the file answer not_found.cipher_key (the "file removed" read).
func TestAnUploadIsSealedUnderTheKeyTheAppChooses(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	clock := ciphertest.NewClock(now)
	ses := domain.Session{ID: "rpg.s1", App: "rpg", Partition: "vale"}
	caller := domain.Caller{Identity: domain.Identity{Subject: "okta|ana"}, Kind: domain.CallerService, Session: &ses}
	for _, c := range []struct {
		setting string
		erased  bool // the participant's erase makes the upload unreadable
	}{{"", false}, {domain.UploadSealPartition, false}, {domain.UploadSealParticipant, true}} {
		t.Run("seal_under "+c.setting, func(t *testing.T) {
			inner := memory.NewArtifactStore()
			ciph := cipher.New(ciphertest.NewFake(clock), clock)
			arts := artifact.Seal(inner, ciph, artifact.HomeScopes(oneSession{ses}))
			settings := domain.AppSettings{App: "rpg"}
			if c.setting != "" {
				settings.Uploads = &domain.UploadSettings{SealUnder: c.setting}
			}
			blobs := usecase.Blobs{Artifacts: arts, Clock: clock, Settings: func(context.Context, string) (domain.AppSettings, error) { return settings, nil }}
			up, err := blobs.Put(ctx, caller, "text/plain", []byte("a scan"))
			require.NoError(t, err)

			_, data, err := blobs.Get(ctx, caller, up.Ref)
			require.NoError(t, err)
			assert.Equal(t, "a scan", string(data))

			require.NoError(t, ciph.Destroy(ctx, domain.ParticipantScope("rpg", "okta|ana")))
			_, _, err = blobs.Get(ctx, caller, up.Ref)
			if c.erased {
				assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "file removed: %v", err)
				return
			}
			require.NoError(t, err, "a partition's upload outlives the participant's key")
		})
	}

	// a store that seals nothing has no key to state: the setting is moot
	plain := usecase.Blobs{Artifacts: memory.NewArtifactStore(), Clock: clock,
		Settings: func(context.Context, string) (domain.AppSettings, error) {
			return domain.AppSettings{App: "rpg", Uploads: &domain.UploadSettings{SealUnder: domain.UploadSealParticipant}}, nil
		}}
	up, err := plain.Put(ctx, caller, "text/plain", []byte("a scan"))
	require.NoError(t, err)
	_, data, err := plain.Get(ctx, caller, up.Ref)
	require.NoError(t, err)
	assert.Equal(t, "a scan", string(data))
}
