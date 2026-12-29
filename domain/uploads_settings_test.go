package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestUploadsSealUnderIsPartitionByDefault(t *testing.T) {
	var none *domain.UploadSettings
	assert.Equal(t, domain.UploadSealPartition, none.SealUnderOrDefault())
	assert.Equal(t, domain.UploadSealPartition, (&domain.UploadSettings{}).SealUnderOrDefault())
	assert.Equal(t, domain.UploadSealParticipant, (&domain.UploadSettings{SealUnder: "participant"}).SealUnderOrDefault())
}

func TestUploadsSealUnderIsValidated(t *testing.T) {
	s := goodSettings()
	require.NoError(t, domain.ValidateSettingsShape(s))
	for _, ok := range []string{"", "partition", "participant"} {
		s.Uploads = &domain.UploadSettings{SealUnder: ok}
		require.NoError(t, domain.ValidateSettingsShape(s), ok)
	}
	s.Uploads = &domain.UploadSettings{SealUnder: "app"}
	err := domain.ValidateSettingsShape(s)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Equal(t, "uploads.seal_under", domain.As(err).Details[0].Field)
}

func TestUploadsSettingsRoundTripAsTheKeyUploads(t *testing.T) {
	var s domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"name":"rpg","uploads":{"seal_under":"participant"}}`), &s))
	require.NotNil(t, s.Uploads)
	assert.Equal(t, "participant", s.Uploads.SealUnder)
	b, err := json.Marshal(s)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"uploads":{"seal_under":"participant"}`)
}
