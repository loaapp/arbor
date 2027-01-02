package loop

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The converter's place in the loop (docs/2026-12-26-design-attachments.md
// §15.3, and its note that the conversion runs in consume): when a message
// that names a file the model cannot read is consumed, the converter for its
// type is asked once for its text; the text is put as a derived blob of the
// session (text/plain, created by the agent's own id, its record naming the
// source, sealed under the partition's key by the store as any session
// content) and the user item holds the derived ref as its handle. The
// journaled item is what a replay and a fork read, so they never convert
// again; a converter that crashed the node before the step committed is
// asked again (at least once, never twice in history). A failure is the note
// the attachment always was: the turn goes on.

// errConvertTimeout is the cancel cause of a conversion that ran past
// attachments.convert_timeout.
var errConvertTimeout = errors.New("the conversion ran past attachments.convert_timeout")

// needsConversion says the loop does not carry a type itself (an image, a
// PDF and the text types are sent as they are): only a type it would note as
// "cannot read" is asked of a converter.
func needsConversion(mime string) bool {
	mime = strings.ToLower(mime)
	return mime != "" && !isImage(mime) && mime != "application/pdf" && !readable(mime)
}

// converted is what one conversion came to: the derived blob, or failed.
type converted struct {
	derived domain.Artifact
	failed  bool
}

// convert asks the converter for the attachment's type, if there is one,
// and keeps what it answers. ok is false when no converter takes the type
// (nothing was asked); a conversion that failed is ok with failed set.
func (r *run) convert(ctx context.Context, at domain.Attachment, art domain.Artifact) (res converted, ok bool) {
	conv, found := r.e.cfg.AttachmentConverters.For(art.Mime)
	if !found || r.e.cfg.Artifacts == nil {
		return converted{}, false
	}
	fail := func(err error) (converted, bool) {
		// the code and the converter's name: never the error's words, which
		// may hold what the converter read
		r.b.audit(map[string]any{"event": "attachment.convert_failed", "converter": conv.Name(), "code": domain.CodeOf(err)})
		r.log.WarnContext(ctx, "an attachment could not be converted; the model is given the note", slog.String("converter", conv.Name()), slog.String("code", domain.CodeOf(err)))
		return converted{failed: true}, true
	}
	want := domain.AttachmentConvertWant{Kind: domain.ConvertToText, MaxBytes: r.cfg.attach.ConvertBytesOrDefault()}
	home := r.agent.SessionID
	src := domain.AttachmentConvertSource{Ref: at.Ref, Mime: art.Mime, Name: at.Name, Bytes: art.Bytes,
		ReadRange: func(ctx context.Context, off, n int64) (domain.ArtifactRange, error) {
			return r.e.cfg.Artifacts.GetRange(ctx, home, at.Ref, off, n)
		}}
	cctx, end := r.convertDeadline(ctx)
	text, err := domain.RunAttachmentConverter(cctx, conv, src, want)
	timedOut := errors.Is(context.Cause(cctx), errConvertTimeout)
	end()
	if err != nil || timedOut {
		if err == nil {
			err = domain.New(domain.CodeConverterUnavailable, "the conversion ran past its deadline")
		}
		return fail(err)
	}
	derived, err := r.e.cfg.Artifacts.Put(ctx, home, "text/plain", []byte(text), r.agent.ID, r.e.cfg.Clock.Now())
	if err != nil {
		return fail(err)
	}
	if derived.Description == "" {
		// the record names its source; a blob the session already held under
		// this content (it dedupes) keeps the description it had
		if err := r.e.cfg.Artifacts.SetDescription(ctx, home, derived.Ref, "converted from "+at.Ref); err != nil {
			return fail(err)
		}
	}
	r.b.stageEvent(domain.LedgerEventAttachmentConverted, domain.AttachmentConvertedPayload{
		Source: at.Ref, Want: want.Kind, Derived: derived.Ref, Converter: conv.Name()})
	return converted{derived: derived}, true
}

// convertDeadline is ctx cancelled with errConvertTimeout past the session's
// attachments.convert_timeout, on the engine's call timers (the injected
// clock's, never the wall clock read here); end releases the watch, once.
func (r *run) convertDeadline(ctx context.Context) (context.Context, func()) {
	cctx, cancel := context.WithCancelCause(ctx)
	limit := r.e.cfg.CallTimers.After(r.cfg.attach.ConvertTimeoutOrDefault())
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-limit:
			cancel(errConvertTimeout)
		case <-stop:
		case <-ctx.Done():
		}
	}()
	return cctx, func() {
		close(stop)
		<-done
		cancel(nil)
	}
}
