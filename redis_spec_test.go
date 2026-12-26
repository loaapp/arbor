package arbor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestParseRedisSpec_Spellings(t *testing.T) {
	cases := []struct {
		in    string
		seeds []string
		tls   bool
		user  string
		ca    string
		ref   string
	}{
		{in: "localhost:6379", seeds: []string{"localhost:6379"}},
		{in: "redis:localhost:6379", seeds: []string{"localhost:6379"}},
		{in: "a:1, b:2", seeds: []string{"a:1", "b:2"}},
		{in: "redis://localhost:6379", seeds: []string{"localhost:6379"}},
		{in: "redis://localhost:6379/", seeds: []string{"localhost:6379"}},
		{in: "rediss://h:6379", seeds: []string{"h:6379"}, tls: true},
		{in: "rediss://app@h:6379,g:6379", seeds: []string{"h:6379", "g:6379"}, tls: true, user: "app"},
		{in: "rediss://app@h:6379?ca=/etc/ca.pem&password_ref=${REDIS_PW}", seeds: []string{"h:6379"}, tls: true, user: "app", ca: "/etc/ca.pem", ref: "${REDIS_PW}"},
		{in: "redis://h:6379?password_ref=${PW}", seeds: []string{"h:6379"}, ref: "${PW}"},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			s, err := parseRedisSpec("ephemeral", c.in)
			require.NoError(t, err)
			assert.Equal(t, c.seeds, s.Seeds)
			assert.Equal(t, c.tls, s.TLS)
			assert.Equal(t, c.user, s.User)
			assert.Equal(t, c.ca, s.CAFile)
			assert.Equal(t, c.ref, s.PasswordRef)
		})
	}
}

func TestParseRedisSpec_Refusals(t *testing.T) {
	cases := map[string]string{
		"a literal password":           "rediss://app:hunter2@h:6379",
		"a literal password, no user":  "rediss://:hunter2@h:6379",
		"a literal password param":     "rediss://h:6379?password=hunter2",
		"a literal password_ref":       "rediss://h:6379?password_ref=hunter2",
		"a secret reference":           "rediss://h:6379?password_ref=secret:redis/pw",
		"an empty address":             "rediss://",
		"an empty address with a user": "rediss://app@",
		"a ca on a plain url":          "redis://h:6379?ca=/x.pem",
		"an unknown parameter":         "rediss://h:6379?insecure=1",
		"a skip-verify parameter":      "rediss://h:6379?skip_verify=true",
		"a path":                       "rediss://h:6379/3",
		"a malformed query":            "rediss://h:6379?%zz",
		"an unknown scheme":            "redis+tls://h:6379",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseRedisSpec("ephemeral", in)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
			assert.NotContains(t, err.Error(), "hunter2", "a refusal never echoes the password")
			e := domain.As(err)
			require.NotEmpty(t, e.Details)
			assert.Equal(t, "ephemeral", e.Details[0].Field)
		})
	}
}

func TestRedisSpec_RedactedShowsNoUserPasswordOrReference(t *testing.T) {
	s, err := parseRedisSpec("ephemeral", "rediss://app@h:6379,g:6379?ca=/etc/ca.pem&password_ref=${PW}")
	require.NoError(t, err)
	assert.Equal(t, "h:6379,g:6379", s.Address())
	assert.NotContains(t, s.String(), "${PW}")
	assert.NotContains(t, s.String(), "app")
}

func TestRedisConn_OptionsFollowTheSpec(t *testing.T) {
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	require.NoError(t, os.WriteFile(ca, testCAPEM(t), 0o600))
	env := func(n string) (string, bool) {
		if n == "PW" {
			return "s3cret", true
		}
		return "", false
	}
	plain, err := parseRedisSpec("ephemeral", "h:6379")
	require.NoError(t, err)
	pc, err := plain.conn(t.Context(), env)
	require.NoError(t, err)
	assert.Nil(t, pc.single(3, nil).TLSConfig)
	assert.Nil(t, pc.cluster(3, nil).TLSConfig)
	assert.Empty(t, pc.single(3, nil).Password)

	s, err := parseRedisSpec("ephemeral", "rediss://app@h.example:6379,g.example:6379?ca="+ca+"&password_ref=${PW}")
	require.NoError(t, err)
	c, err := s.conn(t.Context(), env)
	require.NoError(t, err)

	one := c.single(5, nil)
	require.NotNil(t, one.TLSConfig)
	assert.Equal(t, "h.example", one.TLSConfig.ServerName)
	assert.False(t, one.TLSConfig.InsecureSkipVerify)
	assert.NotNil(t, one.TLSConfig.RootCAs)
	assert.Equal(t, "app", one.Username)
	assert.Equal(t, "s3cret", one.Password)
	assert.Equal(t, "h.example:6379", one.Addr)

	cl := c.cluster(5, nil)
	require.NotNil(t, cl.TLSConfig)
	assert.False(t, cl.TLSConfig.InsecureSkipVerify)
	assert.Empty(t, cl.TLSConfig.ServerName, "each node it discovers is verified by its own host")
	assert.Equal(t, "app", cl.Username)
	assert.Equal(t, "s3cret", cl.Password)
	assert.Equal(t, []string{"h.example:6379", "g.example:6379"}, cl.Addrs)
}

func TestRedisConn_UsesTheSystemRootsWithoutACAFile(t *testing.T) {
	s, err := parseRedisSpec("ephemeral", "rediss://h:6379")
	require.NoError(t, err)
	c, err := s.conn(t.Context(), func(string) (string, bool) { return "", false })
	require.NoError(t, err)
	assert.Nil(t, c.single(1, nil).TLSConfig.RootCAs, "nil means the system roots")
}

func TestRedisConn_ReferenceProblemsNameTheVariableNeverAValue(t *testing.T) {
	s, err := parseRedisSpec("trace_redis", "rediss://h:6379?password_ref=${NOPE}")
	require.NoError(t, err)
	_, err = s.conn(t.Context(), func(string) (string, bool) { return "", false })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NOPE")

	_, err = s.conn(t.Context(), func(string) (string, bool) { return "", true })
	require.Error(t, err, "an empty password is a missing one")

	s2, _ := parseRedisSpec("ephemeral", "rediss://h:6379?ca=/no/such/file.pem")
	_, err = s2.conn(t.Context(), nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

func TestStoreAddress_NeverShowsRedisCredentials(t *testing.T) {
	assert.Equal(t, "h:6379,g:6379", storeAddress("rediss://app@h:6379,g:6379?password_ref=${PW}&ca=/x"))
	assert.Equal(t, "h:6379", storeAddress("redis://h:6379"))
	assert.Equal(t, "h:6379", storeAddress("redis:h:6379"))
}

func TestStoreSpecs_ARedisURLInTheRedisFlagIsTheSpec(t *testing.T) {
	_, eph := Config{PostgresURL: "postgres://x/y", RedisAddr: "rediss://app@h:6379"}.storeSpecs()
	assert.Equal(t, "rediss://app@h:6379", eph)
	_, eph = Config{PostgresURL: "postgres://x/y", RedisAddr: "h:6379"}.storeSpecs()
	assert.Equal(t, "redis:h:6379", eph)
}
