package arbor

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// throwaway is a CA and a server certificate for 127.0.0.1 and localhost,
// made for one test and written nowhere but its temporary directory.
type throwaway struct {
	caPEM []byte
	cert  tls.Certificate
}

func newThrowaway(t *testing.T) throwaway {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	ca, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	require.NoError(t, err)
	return throwaway{
		caPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		cert:  tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
	}
}

// testCAPEM is a certificate authority's PEM, for a test that needs a file
// the node can read as one.
func testCAPEM(t *testing.T) []byte { return newThrowaway(t).caPEM }

// tlsRedis starts miniredis over TLS (the throwaway's certificate), requiring
// user app with password s3cret, and answering INFO cluster as a server that
// is not a cluster (miniredis has no INFO). It returns the CA file's path.
func tlsRedis(t *testing.T) (mr *miniredis.Miniredis, caFile string) {
	t.Helper()
	tw := newThrowaway(t)
	mr = miniredis.NewMiniRedis()
	require.NoError(t, mr.StartTLS(&tls.Config{Certificates: []tls.Certificate{tw.cert}, MinVersion: tls.VersionTLS12}))
	t.Cleanup(mr.Close)
	mr.RequireUserAuth("app", "s3cret")
	mr.Server().SetPreHook(func(c *server.Peer, cmd string, args ...string) bool {
		if cmd != "INFO" {
			return false
		}
		c.WriteBulk("# Cluster\r\ncluster_enabled:0\r\n")
		return true
	})
	caFile = filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caFile, tw.caPEM, 0o600))
	return mr, caFile
}

func envOf(m map[string]string) func(string) (string, bool) {
	return func(n string) (string, bool) { v, ok := m[n]; return v, ok }
}

func TestOpenRedis_OverTLSWithAUserAndAReferencedPassword(t *testing.T) {
	mr, ca := tlsRedis(t)
	ctx := context.Background()
	spec := "rediss://app@" + mr.Addr() + "?ca=" + ca + "&password_ref=${REDIS_PW}"
	s, closer, err := openRedisSpec(ctx, "ephemeral", spec, envOf(map[string]string{"REDIS_PW": "s3cret"}), redisPools{}, nil)
	require.NoError(t, err)
	defer closer()

	key := domain.Key{Session: "tls-test", Name: "k"}
	require.NoError(t, s.Set(ctx, key, []byte("v"), time.Minute, time.Now()))
	got, ok, err := s.Get(ctx, key, time.Now())
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "v", string(got))
}

func TestOpenRedis_AWrongPasswordIsRefusedWithoutTheValue(t *testing.T) {
	mr, ca := tlsRedis(t)
	spec := "rediss://app@" + mr.Addr() + "?ca=" + ca + "&password_ref=${REDIS_PW}"
	_, _, err := openRedisSpec(context.Background(), "ephemeral", spec, envOf(map[string]string{"REDIS_PW": "wr0ng-pw"}), redisPools{}, nil)
	require.Error(t, err)
	t.Logf("refusal: %v", err)
	assert.NotContains(t, err.Error(), "wr0ng-pw")
	assert.NotContains(t, err.Error(), "s3cret")
	assert.NotContains(t, err.Error(), "refused INFO cluster", "a refused login is not a refused INFO")
}

func TestOpenRedis_APlainClientIsRefusedByATLSServer(t *testing.T) {
	mr, _ := tlsRedis(t)
	_, _, err := openRedisSpec(context.Background(), "ephemeral", "redis://app@"+mr.Addr()+"?password_ref=${REDIS_PW}", envOf(map[string]string{"REDIS_PW": "s3cret"}), redisPools{}, nil)
	require.Error(t, err)
}

func TestOpenRedis_ACertificateTheCAFileDoesNotVouchForIsRefused(t *testing.T) {
	mr, _ := tlsRedis(t)
	other := filepath.Join(t.TempDir(), "other.pem")
	require.NoError(t, os.WriteFile(other, testCAPEM(t), 0o600))
	_, _, err := openRedisSpec(context.Background(), "ephemeral", "rediss://app@"+mr.Addr()+"?ca="+other+"&password_ref=${REDIS_PW}", envOf(map[string]string{"REDIS_PW": "s3cret"}), redisPools{}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "certificate")
}

func TestOpenRedis_TheSystemRootsDoNotVouchForAThrowawayCertificate(t *testing.T) {
	mr, _ := tlsRedis(t)
	_, _, err := openRedisSpec(context.Background(), "ephemeral", "rediss://app@"+mr.Addr()+"?password_ref=${REDIS_PW}", envOf(map[string]string{"REDIS_PW": "s3cret"}), redisPools{}, nil)
	require.Error(t, err, "no way to skip verification")
}

func TestOpenRedis_ALiteralPasswordIsRefusedBeforeAnyConnection(t *testing.T) {
	_, _, err := openRedisSpec(context.Background(), "ephemeral", "rediss://app:hunter2@127.0.0.1:1", nil, redisPools{}, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.NotContains(t, err.Error(), "hunter2")
}

func TestBootDescriptionNeverCarriesRedisCredentials(t *testing.T) {
	cfg := Config{Store: "memory", Ephemeral: "rediss://app@h:6379?password_ref=${REDIS_PW}&ca=/x/ca.pem"}
	for k, v := range cfg.storeAddresses() {
		assert.NotContains(t, v, "REDIS_PW", k)
		assert.NotContains(t, v, "app@", k)
		assert.NotContains(t, v, "ca.pem", k)
	}
	assert.Equal(t, "h:6379", cfg.storeAddresses()[domain.StoreEphemeral])
}

// The node's own door: --ephemeral (or --redis) as a rediss:// URL, the
// password read through the environment the node was given.
func TestOpenStores_EphemeralOverTLSReadsThePasswordFromTheNodesEnvironment(t *testing.T) {
	mr, ca := tlsRedis(t)
	cfg := Config{Store: "memory", Ephemeral: "rediss://app@" + mr.Addr() + "?ca=" + ca + "&password_ref=${REDIS_PW}"}
	_, err := openStoresEnv(context.Background(), cfg, envOf(map[string]string{}), nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "REDIS_PW")

	st, err := openStoresEnv(context.Background(), cfg, envOf(map[string]string{"REDIS_PW": "s3cret"}), nil, nil)
	require.NoError(t, err)
	defer st.Close(context.Background())
	key := domain.Key{Session: "tls-test", Name: "k"}
	require.NoError(t, st.Ephemeral.Set(context.Background(), key, []byte("v"), time.Minute, time.Now()))

}
