package arbor

import (
	"context"
	"log/slog"
	"net/url"
	"time"

	contentcipher "github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/content/pii"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/telemetry"
)

// The values of --content-encryption.
const (
	ContentEncryptionAuto = "auto"
	ContentEncryptionOn   = "on"
	ContentEncryptionOff  = "off"
)

// DefaultSearchIndexTTL is how long a node that seals content keeps a built
// search index, plaintext in its memory (--content-search-index-ttl).
const DefaultSearchIndexTTL = 5 * time.Minute

// clearContentEvery is how often a node run with --allow-clear-content says
// so in its log.
const clearContentEvery = time.Hour

// contentPlan is how a node holds content (docs/2026-12-26-design-content-
// encryption.md §14), decided once at boot from the flags, the options an
// embedder gave and the secret plane's cipher.
type contentPlan struct {
	sealed bool
	// cipher is what seals content, nil on a node that stores in clear.
	cipher domain.ContentCipher
	// erasers are the key holders an erase of a scope destroys it in, beside
	// the secret plane's own cipher: whatever seals content. One key source
	// backs both by default; a node an embedder gave a second source still
	// destroys it, so no erase leaves content readable.
	erasers []domain.Destroyer
	// warnings are what is wrong with how the node holds content.
	warnings []domain.NodeWarning
	// clearHourly is a node that runs in clear by an operator's word
	// (--allow-clear-content): it says so every hour.
	clearHourly bool
	// searchIndexTTL is how long the artifacts module keeps a search index
	// built from plaintext (0: until a version moves, a node that stores in
	// clear).
	searchIndexTTL time.Duration
	// source is the key source the cipher seals with (nil when an embedder
	// gave a whole cipher): what a recrypt rotates, replaces and retires
	// through; forget drops the cipher's cached keys; keyTTL is how long
	// another node may keep one.
	source domain.KeySource
	forget domain.KeyForgetter
	keyTTL time.Duration
}

// keySourceOf is the key source a secret plane's cipher is made over, nil
// when it has none (domain.IdentityCipher, an embedder's cipher that hides
// its keys): the source content is sealed with by default, so the key an
// erase destroys for the secret plane is the key it destroys for content.
func keySourceOf(c domain.Cipher) domain.KeySource {
	if k, ok := c.(domain.KeySource); ok {
		return k
	}
	if k, ok := c.(interface{ KeySource() domain.KeySource }); ok {
		return k.KeySource()
	}
	return nil
}

// ParseContentEncryption reads a --content-encryption value: empty is auto.
func ParseContentEncryption(v string) (string, error) {
	switch v {
	case "", ContentEncryptionAuto:
		return ContentEncryptionAuto, nil
	case ContentEncryptionOn, ContentEncryptionOff:
		return v, nil
	}
	return "", domain.Invalid("unknown content-encryption mode",
		domain.FieldDetail("content_encryption", "one_of", "auto, on or off"))
}

// The values of --pii-detector.
const (
	PIIDetectorOff     = "off"
	PIIDetectorBuiltin = "builtin"
)

// ParsePIIDetector reads a --pii-detector value: empty is off.
func ParsePIIDetector(v string) (string, error) {
	switch v {
	case "", PIIDetectorOff:
		return PIIDetectorOff, nil
	case PIIDetectorBuiltin:
		return v, nil
	}
	return "", domain.Invalid("unknown pii-detector mode",
		domain.FieldDetail("pii_detector", "one_of", "off or builtin"))
}

// piiDetectorOf is the detector the node asks about control fields: the
// embedder's (WithPIIDetector), else the one --pii-detector names, else
// the default that flags nothing.
func piiDetectorOf(cfg Config, deps Deps) (domain.PIIDetector, error) {
	if deps.PIIDetector != nil {
		return deps.PIIDetector, nil
	}
	mode, err := ParsePIIDetector(cfg.PIIDetector)
	if err != nil {
		return nil, err
	}
	if mode == PIIDetectorBuiltin {
		return pii.New(), nil
	}
	return domain.NoPII{}, nil
}

// check reads the content flags' ranges.
func (c Config) checkContent() error {
	if _, err := ParseContentEncryption(c.ContentEncryption); err != nil {
		return err
	}
	if _, err := ParsePIIDetector(c.PIIDetector); err != nil {
		return err
	}
	if c.ContentKeyTTL < 0 {
		return domain.Invalid("content key ttl is negative", domain.FieldDetail("content_key_ttl", "range", "0 (a minute) or more"))
	}
	if c.ContentSegmentKiB < 0 || c.ContentSegmentKiB > contentcipher.MaxSegmentKiB {
		return domain.Invalid("content segment size out of range", domain.FieldDetail("content_segment_kib", "range", "0 (1024) to 16384"))
	}
	if c.ContentSearchIndexTTL < 0 {
		return domain.Invalid("content search index ttl is negative", domain.FieldDetail("content_search_index_ttl", "range", "0 (five minutes) or more"))
	}
	return nil
}

// planContent decides whether the node seals content, and with what. The
// secret plane's cipher is made already (nodeCipher), since the default key
// source is its own.
func planContent(ctx context.Context, cfg Config, deps Deps, secretCipher domain.Cipher, clock domain.Clock, logger *slog.Logger) (contentPlan, error) {
	var p contentPlan
	if err := cfg.checkContent(); err != nil {
		return p, err
	}
	mode, _ := ParseContentEncryption(cfg.ContentEncryption)
	var source domain.KeySource
	switch {
	case deps.ContentCipher != nil:
	case deps.ContentKeySource != nil:
		source = deps.ContentKeySource
	default:
		source = keySourceOf(secretCipher)
	}
	// a node on --dev or --in-memory keeps nothing at rest: clear content there
	// is neither refused nor warned about
	resident := !cfg.Dev && !cfg.InMemory
	have := deps.ContentCipher != nil || source != nil
	given := deps.ContentCipher != nil || deps.ContentKeySource != nil
	switch {
	case mode == ContentEncryptionOff && given:
		return p, domain.Invalid("--content-encryption off, and a content cipher or key source is given",
			domain.FieldDetail("content_encryption", "conflict", "an embedder that gives a key source or cipher (WithContentKeySource, WithContentCipher) seals; remove one or the other"))
	case mode == ContentEncryptionOff && resident && !cfg.AllowClearContent:
		return p, domain.Invalid("--content-encryption off stores what users, models and tools say in clear: add --allow-clear-content to run so, or --dev",
			domain.FieldDetail("content_encryption", "refused", "off needs --allow-clear-content on a node that is not --dev"))
	case mode == ContentEncryptionOn && !have:
		return p, domain.New(domain.CodeCipherUnavailable,
			"--content-encryption on needs a key to seal content with: a root key (--master-key-ref, or secret:env/root), or a key source or cipher the embedder gives").WithRetryable(false)
	}
	if mode == ContentEncryptionOff || !have {
		reason := "this node stores content (what users, models and tools say, state, notes, documents) in clear: it has no key to seal it with; give it a root key (--master-key-ref)"
		if mode == ContentEncryptionOff {
			reason = "this node stores content (what users, models and tools say, state, notes, documents) in clear: --content-encryption is off"
			p.clearHourly = resident
		}
		if resident {
			p.warnings = append(p.warnings, domain.NodeWarning{Code: domain.WarningContentInClear, Reason: reason})
			logger.WarnContext(ctx, reason, slog.String("warning", domain.WarningContentInClear))
		}
		return p, nil
	}
	var sealing domain.ContentCipher
	if deps.ContentCipher != nil {
		sealing = deps.ContentCipher
	} else {
		c := contentcipher.New(source, clock)
		sealing = c
		p.source, p.forget = source, c
		c.KeyTTL = cfg.ContentKeyTTL
		c.StaleOK = cfg.ContentKeyStaleOK
		c.SegmentSize = cfg.ContentSegmentKiB << 10
	}
	p.sealed, p.cipher, p.keyTTL = true, sealing, cfg.ContentKeyTTL
	// an erase destroys the scope in what seals content as well as in the
	// secret plane's cipher, whether or not they are one source
	p.erasers = []domain.Destroyer{sealing}
	p.searchIndexTTL = cfg.ContentSearchIndexTTL
	if p.searchIndexTTL == 0 {
		p.searchIndexTTL = DefaultSearchIndexTTL
	}
	if err := p.checkTelemetry(ctx, cfg, logger); err != nil {
		return contentPlan{}, err
	}
	return p, nil
}

// checkTelemetry is the telemetry rule of a node that seals: spans, logs and
// metrics carry no sealed content's plaintext. A model call's prompt and
// reply on its span (--exchanges-otel content) and in the fleet's shared
// trace store (--trace-store-content) are the two flags that put it there,
// so each is refused unless the operator says --exchanges-otel-content-
// unprotected, which is warned of at every boot.
func (p contentPlan) checkTelemetry(ctx context.Context, cfg Config, logger *slog.Logger) error {
	mode, err := cfg.ExchangesOTelMode()
	if err != nil {
		return err
	}
	var flags []string
	if mode == telemetry.GenAIContent {
		flags = append(flags, "--exchanges-otel content")
	}
	if cfg.TraceStoreContent {
		flags = append(flags, "--trace-store-content")
	}
	if len(flags) == 0 {
		return nil
	}
	for _, f := range flags {
		if !cfg.ExchangesOTelContentUnprotected {
			return domain.Invalid(f+" puts prompts and replies in telemetry in clear, and this node seals content: add --exchanges-otel-content-unprotected to say so, or drop "+f,
				domain.FieldDetail("exchanges_otel", "refused", "a sealing node refuses content in telemetry unless --exchanges-otel-content-unprotected is given"))
		}
		logger.WarnContext(ctx, f+" puts prompts and replies in telemetry in clear on a node that seals content (--exchanges-otel-content-unprotected): they leave the node's protection through "+exporterName(cfg),
			slog.String("warning", "content_in_telemetry"))
	}
	return nil
}

// exporterName names where telemetry goes, its host alone: an endpoint's
// credentials are never logged.
func exporterName(cfg Config) string {
	if cfg.OTLPEndpoint == "" {
		return "this node's in-memory telemetry store"
	}
	if u, err := url.Parse(cfg.OTLPEndpoint); err == nil && u.Host != "" {
		return "the OTLP exporter " + u.Host
	}
	return "the OTLP exporter"
}

// scopeEraser is the secret plane as an erase reaches it, and the content
// keys with it: every holder of content keys destroys the scope first, then
// the plane removes the scope's secrets and its own key. A partition's erase
// is therefore key destruction for content whatever source seals it.
type scopeEraser struct {
	plane      *secrets.Plane
	destroyers []domain.Destroyer
}

// Erase implements usecase.ScopeEraser.
func (e scopeEraser) Erase(ctx context.Context, scope domain.ScopeKey) (domain.ScopeErased, error) {
	for _, d := range e.destroyers {
		if err := d.Destroy(ctx, scope); err != nil {
			return domain.ScopeErased{Scope: scope}, err
		}
	}
	return e.plane.Erase(ctx, scope)
}

// runClearContentLog says every hour that the node stores content in clear.
func runClearContentLog(logger *slog.Logger, wait func(context.Context) bool) func(context.Context) {
	return func(ctx context.Context) {
		for {
			logger.ErrorContext(ctx, "this node stores content in clear (--content-encryption off, --allow-clear-content): what users, models and tools say is readable in its stores and backups",
				slog.String("warning", domain.WarningContentInClear))
			if !wait(ctx) {
				return
			}
		}
	}
}
