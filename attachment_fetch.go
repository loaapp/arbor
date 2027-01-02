package arbor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/egress"
)

// The attachment fetcher (docs/2026-12-26-design-attachments.md §7): what an
// A2A url part is fetched with where attachments.fetch_urls is on. It is
// the node's egress (the outbound module's and arbor:http's) applied to one
// GET: https only, the name's every address and every redirect's checked by
// the address guard, the transport's dialer checking again at connect time
// (WithHTTPTransport replaces it, as for the webhooks), no credential and no
// cookie, at most three redirects, the body read no further than the size the
// actor accepts plus one byte, a timeout.

// attachmentFetchTimeout bounds one fetch, the connection and the body.
const attachmentFetchTimeout = 30 * time.Second

// maxAttachmentRedirects is how many redirects a fetch follows.
const maxAttachmentRedirects = 3

type guardedFetcher struct {
	guard    *egress.Guard
	resolver egress.Resolver
	rt       http.RoundTripper
}

// newAttachmentFetcher is the fetcher over the node's guard (--http-allow and
// the node's own address), transport and resolver.
func newAttachmentFetcher(cfg Config, deps Deps) (domain.AttachmentFetcher, error) {
	var self []string
	if cfg.Listen != "" {
		self = append(self, cfg.Listen)
	}
	guard, err := egress.New(cfg.HTTPAllow, self)
	if err != nil {
		return nil, domain.Invalid("--http-allow takes CIDRs and host:port pairs", domain.FieldDetail("http_allow", "format", err.Error()))
	}
	var resolver egress.Resolver = net.DefaultResolver
	if deps.HTTPResolver != nil {
		resolver = deps.HTTPResolver
	}
	rt := deps.HTTPTransport
	if rt == nil {
		rt = guard.Transport()
	}
	return &guardedFetcher{guard: guard, resolver: resolver, rt: rt}, nil
}

// refuse is a url the node will not fetch.
func refuseURL(reason string) error {
	return domain.New(domain.CodeAttachmentURL, "this node does not fetch that url: "+reason).
		WithDetails(domain.FieldDetail("url", "refused", reason))
}

// check is the guard on one url of the fetch: https, no credential in it, and
// every address its host resolves to one the guard lets through.
func (f *guardedFetcher) check(ctx context.Context, u *url.URL) error {
	if !strings.EqualFold(u.Scheme, "https") {
		return refuseURL("only https urls are fetched, not " + u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return refuseURL("it names no host")
	}
	if u.User != nil {
		return refuseURL("a url with a user name or password in it is not fetched")
	}
	if _, err := f.guard.Check(ctx, u, f.resolver); err != nil {
		var refused *egress.Refused
		var unresolved *egress.Unresolved
		var bad *egress.BadTarget
		switch {
		case errors.As(err, &refused):
			return refuseURL("its address is refused: " + refused.Reason)
		case errors.As(err, &unresolved):
			return refuseURL(unresolved.Host + " does not resolve")
		case errors.As(err, &bad):
			return refuseURL(bad.Reason)
		}
		return domain.New(domain.CodeAttachmentFetchUnavailable, "the address guard could not judge the url").WithCause(err).WithRetryable(true)
	}
	return nil
}

// Fetch implements domain.AttachmentFetcher.
func (f *guardedFetcher) Fetch(ctx context.Context, raw string, maxBytes int64) (domain.FetchedAttachment, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return domain.FetchedAttachment{}, refuseURL("it is not a url")
	}
	if err := f.check(ctx, u); err != nil {
		return domain.FetchedAttachment{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, attachmentFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return domain.FetchedAttachment{}, refuseURL("it is not a url a request can be made for")
	}
	req.Header.Set("User-Agent", "Arbor/"+Version)
	client := &http.Client{Transport: f.rt, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) > maxAttachmentRedirects {
			return refuseURL(fmt.Sprintf("it redirects more than %d times", maxAttachmentRedirects))
		}
		return f.check(next.Context(), next.URL)
	}}
	resp, err := client.Do(req)
	if err != nil {
		if de := domain.As(err); de != nil {
			return domain.FetchedAttachment{}, de
		}
		if ctx.Err() != nil {
			return domain.FetchedAttachment{}, domain.New(domain.CodeAttachmentFetchUnavailable, "the url did not answer in time").WithRetryable(true)
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return domain.FetchedAttachment{}, domain.New(domain.CodeAttachmentFetchUnavailable, "the url could not be reached: "+err.Error()).WithRetryable(true)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return domain.FetchedAttachment{}, refuseURL(fmt.Sprintf("the server answered %d", resp.StatusCode))
	}
	tooLarge := func() error {
		return domain.New(domain.CodeAttachmentURLTooLarge, fmt.Sprintf("the file is larger than the %d bytes this actor takes", maxBytes)).
			WithDetails(domain.FieldDetail("url", domain.DetailMaxBytes, fmt.Sprintf("at most %d bytes", maxBytes)))
	}
	if resp.ContentLength > maxBytes {
		return domain.FetchedAttachment{}, tooLarge()
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return domain.FetchedAttachment{}, domain.New(domain.CodeAttachmentFetchUnavailable, "the url's body could not be read to its end").WithCause(err).WithRetryable(true)
	}
	if int64(len(data)) > maxBytes {
		return domain.FetchedAttachment{}, tooLarge()
	}
	name := path.Base(resp.Request.URL.Path)
	if name == "/" || name == "." {
		name = ""
	}
	return domain.FetchedAttachment{Data: data, Mime: domain.NormalMime(resp.Header.Get("Content-Type")), Name: name}, nil
}
