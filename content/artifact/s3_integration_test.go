//go:build integration

package artifact_test

import (
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/artifacttest"
	"github.com/loaapp/arbor/store/s3"
)

var bucketSeq int

func s3Store(t *testing.T) *s3.ArtifactStore {
	t.Helper()
	srv := httptest.NewServer(gofakes3.New(s3mem.New()).Server())
	t.Cleanup(srv.Close)
	client := awss3.New(awss3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(srv.URL),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider("k", "s", ""),
	})
	bucketSeq++
	bucket := "arbor-sealed-" + strconv.Itoa(bucketSeq)
	_, err := client.CreateBucket(t.Context(), &awss3.CreateBucketInput{Bucket: &bucket})
	require.NoError(t, err)
	s, err := s3.New(client, bucket, "")
	require.NoError(t, err)
	return s
}

// The same contract, through the sealing decorator, over S3's stand-in: the
// ranged read is a Range request.
func TestTheSealedStorePassesTheContractOnS3(t *testing.T) {
	var r *rig
	artifacttest.RunKeyed(t, func(t *testing.T) domain.ArtifactStore { r = newRig(s3Store(t), nil); return r.store },
		func(h string, d []byte) string { return r.refOf(h, d) })
}

func TestTheSealedStoreReadsARangeOverS3(t *testing.T) {
	r := newRig(s3Store(t), nil)
	data := randBytes(t, 3<<20+777)
	a, err := r.store.Put(ctx, "s1", "application/octet-stream", data, "agent", t0)
	require.NoError(t, err)
	g, err := r.store.GetRange(ctx, "s1", a.Ref, 1<<20+5, 100)
	require.NoError(t, err)
	require.Equal(t, data[1<<20+5:1<<20+105], g.Data)
	require.EqualValues(t, len(data), g.Total)
	_, got, err := r.store.Get(ctx, "s1", a.Ref)
	require.NoError(t, err)
	require.Equal(t, data, got)
}
