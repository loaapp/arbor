package kernel

import (
	"context"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The control fields the PII detector guards (docs/2026-12-26-design-content-
// encryption.md §14A, wave C11): an external id, a label's value and an
// actor's instance key. A value the detector flags is stored as its digest
// form (domain.PIIForm: the keyed digest of its text under the app's scope)
// in the column that is the field's key, so the unique indexes, the equality
// filters and the listing's SQL read it as they read a clear one, and its
// sealed text in a column beside it; a read through the codec gives the text
// back. A value that is not flagged is stored as it was written. The digest
// is under the app's scope, not the partition's, because an external id is
// unique per app and a label is filtered across an app's partitions; the
// sealed text is under the session's content scope, so an erase of a
// partition leaves only a digest nobody can turn back into text.

// The classes of the sealed texts.
const (
	classPIIExternal = "kernel.pii.external_id"
	classPIILabel    = "kernel.pii.label"
	classPIIInstance = "kernel.pii.instance_key"
)

func (k codec) guard() domain.PIIGuard { return domain.PIIGuard{Detector: k.pii, Digest: k.c} }

// sealControl returns s with its external id and labels stored as the
// detector says: a flagged one as its digest form with the sealed text
// beside it. s's own maps are not changed.
func (k codec) sealControl(ctx context.Context, scope domain.ScopeKey, s domain.Session) (domain.Session, error) {
	g := k.guard()
	if !g.Active() {
		return s, nil
	}
	flagged, err := g.Flagged(ctx, s.App, domain.PIIWhereExternalID, "external_id", s.ExternalID)
	if err != nil {
		return s, err
	}
	if flagged {
		form, err := g.Form(ctx, s.App, s.ExternalID)
		if err != nil {
			return s, err
		}
		if s.ExternalSealed, err = k.c.Seal(ctx, scope, classPIIExternal, []byte(s.ExternalID)); err != nil {
			return s, err
		}
		s.ExternalID = form
	}
	s.Labels, s.LabelSealed, err = k.sealLabels(ctx, scope, s.App, s.Labels)
	return s, err
}

// sealLabels is labels with each flagged value replaced by its digest form,
// and the sealed texts of those by label name; the keys are sorted so the
// detector is asked in a fixed order.
func (k codec) sealLabels(ctx context.Context, scope domain.ScopeKey, app string, labels map[string]string) (map[string]string, map[string]string, error) {
	g := k.guard()
	if !g.Active() || len(labels) == 0 {
		return labels, nil, nil
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var stored, sealed map[string]string
	for _, key := range keys {
		v := labels[key]
		flagged, err := g.Flagged(ctx, app, domain.PIIWhereLabel, "labels."+key, v)
		if err != nil {
			return nil, nil, err
		}
		if !flagged {
			continue
		}
		if stored == nil {
			stored, sealed = make(map[string]string, len(labels)), map[string]string{}
			for a, b := range labels {
				stored[a] = b
			}
		}
		if stored[key], err = g.Form(ctx, app, v); err != nil {
			return nil, nil, err
		}
		if sealed[key], err = k.c.Seal(ctx, scope, classPIILabel, []byte(v)); err != nil {
			return nil, nil, err
		}
	}
	if stored == nil {
		return labels, nil, nil
	}
	return stored, sealed, nil
}

// openControl is s with the sealed external id and labels opened: the text in
// place of the digest form, the digest forms of the labels in LabelDigests.
func (k codec) openControl(ctx context.Context, scope domain.ScopeKey, s domain.Session) (domain.Session, error) {
	if s.ExternalSealed != "" {
		b, err := k.c.Open(ctx, scope, classPIIExternal, s.ExternalSealed)
		if err != nil {
			return s, err
		}
		s.ExternalID, s.ExternalSealed = string(b), ""
	}
	if len(s.LabelSealed) > 0 {
		labels := make(map[string]string, len(s.Labels))
		for a, b := range s.Labels {
			labels[a] = b
		}
		digests := make(map[string]string, len(s.LabelSealed))
		for key, text := range s.LabelSealed {
			b, err := k.c.Open(ctx, scope, classPIILabel, text)
			if err != nil {
				return s, err
			}
			digests[key], labels[key] = labels[key], string(b)
		}
		s.Labels, s.LabelDigests, s.LabelSealed = labels, digests, nil
	}
	return s, nil
}

// sealInstanceKey returns a with its instance key, and the name that carries
// it, stored as the detector says.
func (k codec) sealInstanceKey(ctx context.Context, scope domain.ScopeKey, a domain.Agent) (domain.Agent, error) {
	g := k.guard()
	if !g.Active() || a.InstanceKey == "" {
		return a, nil
	}
	app, template, _, err := domain.ParseDefinitionURN(a.DefinitionURN)
	if err != nil {
		return a, err
	}
	flagged, err := g.Flagged(ctx, app, domain.PIIWhereInstanceKey, "instance_key", a.InstanceKey)
	if err != nil || !flagged {
		return a, err
	}
	form, err := g.Form(ctx, app, a.InstanceKey)
	if err != nil {
		return a, err
	}
	if a.InstanceKeySealed, err = k.c.Seal(ctx, scope, classPIIInstance, []byte(a.InstanceKey)); err != nil {
		return a, err
	}
	if a.Name == domain.InstanceName(template, a.InstanceKey) {
		a.Name = domain.InstanceName(template, form)
	}
	a.InstanceKey = form
	return a, nil
}

// openInstanceKey is a with its sealed instance key opened; its Name keeps
// the digest form.
func (k codec) openInstanceKey(ctx context.Context, scope domain.ScopeKey, a domain.Agent) (domain.Agent, error) {
	if a.InstanceKeySealed == "" {
		return a, nil
	}
	b, err := k.c.Open(ctx, scope, classPIIInstance, a.InstanceKeySealed)
	if err != nil {
		return a, err
	}
	a.InstanceKey, a.InstanceKeySealed = string(b), ""
	return a, nil
}

// sealCommitLabels stores a commit's labels as the detector says: a flagged
// value as its digest form in Out.Labels and in the step's labels note (a
// clear note: the digest form is what it may hold), the sealed text in
// LabelSealed.
func (k codec) sealCommitLabels(ctx context.Context, scope domain.ScopeKey, app string, c domain.StepCommit) (domain.StepCommit, error) {
	stored, sealed, err := k.sealLabels(ctx, scope, app, c.Out.Labels)
	if err != nil || len(sealed) == 0 {
		return c, err
	}
	c.Out.Labels, c.LabelSealed = stored, sealed
	notes := make([]domain.Note, len(c.Out.Notes))
	for i, n := range c.Out.Notes {
		if n.Type == domain.NoteLabels {
			n = domain.LabelsNote(stored)
		}
		notes[i] = n
	}
	c.Out.Notes = notes
	return c, nil
}

// filterAlts fills a filter's digest forms (ExternalIDAlt, LabelAlts) so a
// lookup finds a value whether it was stored clear or flagged. Only a node
// with a detector can have stored one; a filter that names no app cannot be
// digested and finds clear values alone.
func (k codec) filterAlts(ctx context.Context, f domain.SessionFilter) (domain.SessionFilter, error) {
	g := k.guard()
	if !g.Active() || f.App == "" {
		return f, nil
	}
	var err error
	if f.ExternalID != "" && !strings.HasPrefix(f.ExternalID, domain.PIIFormPrefix) {
		if f.ExternalIDAlt, err = g.Form(ctx, f.App, f.ExternalID); err != nil {
			return f, err
		}
	}
	if len(f.Labels) > 0 {
		f.LabelAlts = make(map[string]string, len(f.Labels))
		for key, v := range f.Labels {
			if f.LabelAlts[key], err = g.Form(ctx, f.App, v); err != nil {
				return f, err
			}
		}
	}
	return f, nil
}
