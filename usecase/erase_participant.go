package usecase

import (
	"context"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// EraseParticipant erases what the secret plane holds for one person of
// an app (DELETE /v1/admin/apps/{app}/participants/{subject}/data): their
// scope's secrets (a connection's tokens among them) and their key, after
// which nothing sealed under it, in a backup or an archive, opens again
// (docs/configuration-model.md §7, erase is key destruction). Their
// sessions and the modules' notes about them are not this use case's
// (a session is purged by its rows; the memory module has no erase by
// person yet). An operator's action, refused to a token bound to a
// partition: a person is app-wide.
type EraseParticipant struct {
	Secrets ScopeEraser // nil: the node has no secret plane
	// Modules removes what the node's modules keep about the person across
	// sessions (the connections module's statuses), after the plane; nil:
	// none do.
	Modules ParticipantModules
	// Coord finds the sessions the person is in, and Artifacts holds the
	// files they made there: their uploads are deleted, before the key
	// (nil either: no file is looked for).
	Coord     domain.Sessions
	Artifacts domain.ArtifactStore
}

// ParticipantModules is the node's modules as a participant's erase asks
// them (module.ParticipantDeleter, over the registry).
type ParticipantModules interface {
	DeleteParticipant(ctx context.Context, app, subject string) error
}

// EraseParticipantCmd names the person.
type EraseParticipantCmd struct {
	App, Subject string
}

// EraseParticipantResult is what the secret plane destroyed.
type EraseParticipantResult struct {
	App     string
	Subject string
	Secrets domain.ScopeErased
	// Sessions are the sessions whose homes the erase looked in (the ones the
	// person is a participant of): what a residue check asks about
	// (ResidueCmd.Subject).
	Sessions []string
	// Blobs is how many files the person made that the erase deleted.
	Blobs int
	// DerivedKept is how many files made from what it deleted (a converter's
	// text, sealed under the partition's key) stay.
	DerivedKept int
}

// Do runs the command as the identity in ctx.
func (u EraseParticipant) Do(ctx context.Context, cmd EraseParticipantCmd) (EraseParticipantResult, error) {
	app := strings.TrimSpace(cmd.App)
	var details []domain.Detail
	if app == "" {
		details = append(details, domain.FieldDetail("app", "required", "the app whose participant to erase"))
	}
	if cmd.Subject == "" {
		details = append(details, domain.FieldDetail("subject", "required", "the participant's subject"))
	}
	if len(details) > 0 {
		return EraseParticipantResult{}, domain.Invalid("invalid erase", details...)
	}
	scope := domain.ParticipantScope(app, cmd.Subject)
	if err := scope.Check("subject"); err != nil {
		return EraseParticipantResult{}, err
	}
	if err := domain.IdentityFrom(ctx).StandsIn(""); err != nil {
		return EraseParticipantResult{}, err
	}
	if u.Secrets == nil {
		return EraseParticipantResult{}, domain.Unavailable("this node has no secret plane", nil).WithRetryable(false)
	}
	// their files first, while the key that may seal them still opens the
	// records: a failure here stops the erase before the key goes, and a
	// second call finishes
	files, err := u.eraseFiles(ctx, app, cmd.Subject)
	if err != nil {
		return EraseParticipantResult{}, err
	}
	out, err := u.Secrets.Erase(ctx, scope)
	if err != nil {
		return files.result(app, cmd.Subject, domain.ScopeErased{}), err
	}
	if u.Modules != nil {
		if err := u.Modules.DeleteParticipant(ctx, app, cmd.Subject); err != nil {
			return EraseParticipantResult{}, err
		}
	}
	return files.result(app, cmd.Subject, out), nil
}

// erasedFiles is what the erase of a person's files did.
type erasedFiles struct {
	sessions    []string
	blobs       int
	derivedKept int
}

func (f erasedFiles) result(app, subject string, secrets domain.ScopeErased) EraseParticipantResult {
	return EraseParticipantResult{App: app, Subject: subject, Secrets: secrets, Sessions: f.sessions, Blobs: f.blobs, DerivedKept: f.derivedKept}
}

// eraseFiles deletes the files the person made (the blobs whose creator is
// their subject: an upload, an A2A file) from the home of every session of
// the app they are a participant of, archived ones and replays included, and
// counts the files agents made of them that stay: the text a converter made
// of an upload is sealed under the partition's key and named after its
// source ("converted from <ref>"), so it is readable until the partition's
// key goes, as docs/2026-12-26-design-attachments.md §10 says, and the
// answer says how many there are so the app can remove what they hold by its
// own erase. A person who left a session (no longer a participant) is not
// found by the kernel's index of present participants; so the pass reads
// the app's session rows in pages (the cursor of the listing; a failure
// says erase again) and keeps those whose participant rows, which stay
// after a leave with their LeftAt, name the subject. No kernel read, index
// or procedure was added for it: the cost is one pass over the app's
// sessions per erase, and a blob's home is listed only for a match.
func (u EraseParticipant) eraseFiles(ctx context.Context, app, subject string) (erasedFiles, error) {
	var out erasedFiles
	if u.Coord == nil || u.Artifacts == nil {
		return out, nil
	}
	f := domain.SessionFilter{App: app, Status: domain.SessionStatusAll, Kind: domain.SessionKindAny, Limit: erasePage}
	for {
		page, err := u.Coord.FindSessions(ctx, f)
		if err != nil {
			return out, err
		}
		for _, s := range page {
			if !tookPart(s, subject) {
				continue
			}
			out.sessions = append(out.sessions, s.ID)
			list, err := u.Artifacts.List(ctx, s.ID)
			if err != nil {
				return out, fmt.Errorf("erase participant %s of %s: list the files of session %s (erase again to finish): %w", subject, app, s.ID, err)
			}
			gone := map[string]bool{}
			for _, a := range list {
				if a.CreatedBy != subject {
					continue
				}
				if _, err := u.Artifacts.Delete(ctx, s.ID, a.Ref); err != nil {
					return out, fmt.Errorf("erase participant %s of %s: delete file %s of session %s (erase again to finish): %w", subject, app, a.Ref, s.ID, err)
				}
				gone[a.Ref] = true
				out.blobs++
			}
			for _, a := range list {
				for ref := range gone {
					if strings.Contains(a.Description, ref) {
						out.derivedKept++
						break
					}
				}
			}
		}
		if len(page) < erasePage {
			return out, nil
		}
		c := domain.CursorOf(page[len(page)-1])
		f.After = &c
	}
}

// tookPart says the session's participant rows, present or left, name the
// subject.
func tookPart(s domain.Session, subject string) bool {
	for _, p := range s.Participants {
		if p.Subject == subject {
			return true
		}
	}
	return false
}
