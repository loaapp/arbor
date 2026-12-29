package arbor

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"

	goredis "github.com/redis/go-redis/v9"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
)

// redisSpec is one Redis instance as an operator names it (--ephemeral,
// --redis, --trace-redis): a host:port (or several comma-separated seeds,
// as ever), or a URL, redis:// for a plain connection and rediss:// for TLS:
//
//	rediss://[user@]host:port[,host:port…][?ca=/path/ca.pem][&password_ref=${NAME}]
//
// TLS verifies the server against the system roots, or against the CA file
// alone when ca names one; no spelling skips the verification. The password
// is never part of the spec: password_ref names the process variable that
// holds it (only the ${NAME} form: the secret plane is not open when the
// ephemeral store is). A URL that carries one is refused at boot.
type redisSpec struct {
	Seeds       []string
	TLS         bool
	User        string
	CAFile      string
	PasswordRef string // "${NAME}"
	field       string // the setting the spec came from, for a refusal's detail
}

var redisPasswordRefForm = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)

// parseRedisSpec reads a spec. field names the setting it came from
// ("ephemeral", "trace_redis"), carried by a refusal. A refusal never repeats
// the spec: it may hold a password someone put where none belongs.
func parseRedisSpec(field, spec string) (redisSpec, error) {
	bad := func(msg string) (redisSpec, error) {
		return redisSpec{}, domain.Invalid("redis spec: "+msg, domain.FieldDetail(field, "format", msg))
	}
	s := redisSpec{field: field}
	rest := strings.TrimSpace(spec)
	isURL := false
	switch {
	case strings.HasPrefix(rest, "rediss://"):
		s.TLS, isURL, rest = true, true, strings.TrimPrefix(rest, "rediss://")
	case strings.HasPrefix(rest, "redis://"):
		isURL, rest = true, strings.TrimPrefix(rest, "redis://")
	case strings.HasPrefix(rest, "redis:"):
		rest = strings.TrimPrefix(rest, "redis:")
	}
	if !isURL && strings.Contains(rest, "://") {
		return bad("the scheme is redis:// or rediss://")
	}
	if isURL {
		var query string
		rest, query, _ = strings.Cut(rest, "?")
		if q, err := parseRedisQuery(query); err != nil {
			return bad(err.Error())
		} else {
			s.CAFile, s.PasswordRef = q.ca, q.passwordRef
		}
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			if rest[i:] != "/" {
				return bad("a database path is not used (the store is one database)")
			}
			rest = rest[:i]
		}
		if i := strings.LastIndexByte(rest, '@'); i >= 0 {
			info := rest[:i]
			rest = rest[i+1:]
			if strings.Contains(info, ":") {
				return bad("the URL carries a password: name its variable with ?password_ref=${NAME}")
			}
			u, err := url.PathUnescape(info)
			if err != nil {
				return bad("the user is not valid")
			}
			s.User = u
		}
		if s.CAFile != "" && !s.TLS {
			return bad("ca is for rediss:// only")
		}
	}
	for _, a := range strings.Split(rest, ",") {
		if a = strings.TrimSpace(a); a != "" {
			s.Seeds = append(s.Seeds, a)
		}
	}
	if len(s.Seeds) == 0 {
		return redisSpec{}, domain.Invalid("redis address is empty", domain.FieldDetail(field, "required", "an address"))
	}
	return s, nil
}

type redisQuery struct{ ca, passwordRef string }

func parseRedisQuery(raw string) (redisQuery, error) {
	var q redisQuery
	if raw == "" {
		return q, nil
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		return q, errors.New("the query is not valid")
	}
	for k, v := range vals {
		switch k {
		case "ca":
			q.ca = v[0]
		case "password_ref":
			q.passwordRef = v[0]
			if !redisPasswordRefForm.MatchString(q.passwordRef) {
				return q, errors.New("password_ref is a ${NAME} reference to a process variable (a secret: reference is not available where the ephemeral store opens)")
			}
		case "password":
			return q, errors.New("the URL carries a password: name its variable with ?password_ref=${NAME}")
		default:
			return q, errors.New("unknown parameter " + k + " (ca, password_ref)")
		}
	}
	return q, nil
}

// Address is the instances' addresses alone, comma-separated: the form the
// boot's description of its stores and a log line carry.
func (s redisSpec) Address() string { return strings.Join(s.Seeds, ",") }

// String is the spec as it may be printed: the address, never the user, the
// reference or the CA file's path.
func (s redisSpec) String() string { return s.Address() }

// redisConn is a spec resolved: what every client of one instance is built
// from, the one place the options of both pools and of the cluster client
// come from.
type redisConn struct {
	Seeds    []string
	User     string
	Password string
	TLS      *tls.Config // nil: plain
}

// conn resolves the password (the process variable the reference names, read
// through lookup) and reads the CA file. lookup nil is the process's own (processEnv).
func (s redisSpec) conn(ctx context.Context, lookup func(string) (string, bool)) (redisConn, error) {
	if lookup == nil {
		lookup = processEnv
	}
	c := redisConn{Seeds: s.Seeds, User: s.User}
	if s.PasswordRef != "" {
		pw, err := secrets.ResolveRootRef(ctx, nil, lookup, s.PasswordRef)
		if err != nil {
			return redisConn{}, domain.Invalid("redis password: "+s.PasswordRef+" does not resolve on this node",
				domain.FieldDetail(s.field, "unresolved", s.PasswordRef))
		}
		if pw == "" {
			return redisConn{}, domain.Invalid("redis password: "+s.PasswordRef+" is empty", domain.FieldDetail(s.field, "unresolved", s.PasswordRef))
		}
		c.Password = pw
	}
	if s.TLS {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if s.CAFile != "" {
			pemBytes, err := os.ReadFile(s.CAFile)
			if err != nil {
				return redisConn{}, domain.Invalid("redis ca file cannot be read", domain.FieldDetail(s.field, "unreadable", s.CAFile))
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pemBytes) {
				return redisConn{}, domain.Invalid("redis ca file holds no certificate", domain.FieldDetail(s.field, "format", s.CAFile))
			}
			cfg.RootCAs = pool
		}
		c.TLS = cfg
	}
	return c, nil
}

// single is the options of a client of the first seed; the server's name the
// certificate must carry is that seed's host.
func (c redisConn) single(poolSize int, dial redisDialer) *goredis.Options {
	o := &goredis.Options{
		Addr:                  c.Seeds[0],
		Username:              c.User,
		Password:              c.Password,
		PoolSize:              poolSize,
		MaxRetries:            redisMaxRetries,
		DialerRetries:         redisDialerRetries,
		DialTimeout:           redisDialTimeout,
		ReadTimeout:           redisReadTimeout,
		WriteTimeout:          redisWriteTimeout,
		ContextTimeoutEnabled: true,
		Dialer:                dial,
	}
	if c.TLS != nil {
		o.TLSConfig = c.TLS.Clone()
		o.TLSConfig.ServerName = hostOf(c.Seeds[0])
	}
	return o
}

// cluster is the options of a cluster client; PoolSize is one a server node.
// Its TLS config, user and password apply to every node it discovers, whose
// certificates are checked against each node's own host (no ServerName).
func (c redisConn) cluster(poolSize int, dial redisDialer) *goredis.ClusterOptions {
	o := &goredis.ClusterOptions{
		Addrs:                 c.Seeds,
		Username:              c.User,
		Password:              c.Password,
		PoolSize:              poolSize,
		MaxRetries:            redisMaxRetries,
		DialerRetries:         redisDialerRetries,
		DialTimeout:           redisDialTimeout,
		ReadTimeout:           redisReadTimeout,
		WriteTimeout:          redisWriteTimeout,
		ContextTimeoutEnabled: true,
		Dialer:                dial,
	}
	if c.TLS != nil {
		o.TLSConfig = c.TLS.Clone()
	}
	return o
}

type redisDialer = func(ctx context.Context, network, addr string) (net.Conn, error)

func hostOf(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}
