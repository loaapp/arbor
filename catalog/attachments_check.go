package catalog

import (
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// AttachmentAPI is what the node knows of what one model API carries as
// input: the provider's Capabilities.Images and Capabilities.Files.
type AttachmentAPI struct {
	Images, Files bool
}

// AttachmentNode is what the node knows that the attachment check reads
// (docs/2026-12-26-design-attachments.md §4): which APIs carry images and
// files. A converter is not read: the loop asks one only for a type it does
// not carry as an image or file part (not an image, not a PDF, not a text
// type), so none makes an image or PDF declaration deployable on a model that
// cannot take it. The root supplies it; the zero value knows nothing and
// checks nothing beyond the ceiling list.
type AttachmentNode struct {
	// API is the capabilities of a model API by name; ok is false for one
	// the node does not know (an agent on it is not checked).
	API func(api string) (AttachmentAPI, bool)
}

// imageTypes and pdfType are the types whether a model takes them depends
// on its API (Capabilities.Images, Capabilities.Files): what a declared
// family or a widened ceiling is expanded to. A text type is inlined by the
// loop for every model, and any other type is a note whatever the model.
var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

const pdfType = "application/pdf"

// AttachmentDetails are the blocking details for each agent whose
// declaration (AgentDef.Accepts) the node cannot serve, one per declared
// type, in the agent's order (docs/2026-12-26-design-attachments.md §4, D12):
//
//   - a type (or a family, image/*) with nothing of it on the node's ceiling
//     list (attachments.types of s) is refused, code DetailCeiling;
//   - a type on the ceiling that a candidate of the agent's model policy (its
//     model and its fallbacks, resolved as ReasoningWarnings resolves them)
//     cannot take is refused, code DetailModelCannotTake, naming the agent,
//     the type and the candidate: an image needs an API that carries images, a
//     PDF one that carries files, whatever converter the node plugs (the
//     loop converts neither yet). A family is expanded to the image and PDF
//     types it covers within the ceiling; the refusal names the ones left.
//
// A candidate whose API the node does not know, or that names none (it
// would take the node's base model's), is not checked, as no model named is
// not. Every field is agents.<name>.accepts.types[i], the declaration's own.
func AttachmentDetails(m domain.Manifest, s domain.AppSettings, n AttachmentNode) []domain.Detail {
	var out []domain.Detail
	ceiling := s.Attachments.TypesOrDefault()
	for _, name := range sortedKeys(m.Agents) {
		acc := m.Agents[name].Accepts
		if acc == nil {
			continue
		}
		var candidates []domain.ModelConfig
		if cfg, ok := agentModelConfig(m, s, name); ok && cfg.Model != "" {
			candidates = cfg.Policy().Candidates
		}
		for i, t := range acc.Types {
			field := fmt.Sprintf("agents.%s.accepts.types[%d]", name, i)
			var concrete []string // the types this declaration means that the model's API decides
			within := false
			for _, t2 := range append(append([]string(nil), imageTypes...), pdfType) {
				if domain.MimeMatches([]string{t}, t2) && domain.MimeMatches(ceiling, t2) {
					concrete = append(concrete, t2)
				}
			}
			switch {
			case len(concrete) > 0:
				within = true
			case domain.MimeMatches(ceiling, t):
				within = true // an exact type on the list (or a family of it): text and the like
			case strings.HasSuffix(t, "/*"):
				for _, c := range ceiling {
					if strings.HasPrefix(c, strings.TrimSuffix(t, "*")) {
						within = true
					}
				}
			}
			if !within {
				out = append(out, domain.FieldDetail(field, domain.DetailCeiling,
					fmt.Sprintf("agent %q accepts %s, which is outside the node's attachments.types (%s); widen the list or accept a type on it", name, t, strings.Join(ceiling, ", "))))
				continue
			}
			if n.API == nil {
				continue
			}
			for _, cand := range candidates {
				caps, known := AttachmentAPI{}, false
				if cand.API != "" {
					caps, known = n.API(cand.API)
				}
				if !known {
					continue
				}
				var refused []string
				for _, t2 := range concrete {
					takes := caps.Files
					if strings.HasPrefix(t2, "image/") {
						takes = caps.Images
					}
					if !takes {
						refused = append(refused, t2)
					}
				}
				if len(refused) == 0 {
					continue
				}
				out = append(out, domain.FieldDetail(field, domain.DetailModelCannotTake,
					fmt.Sprintf("agent %q accepts %s, but its model %s (API %s) cannot take %s (a converter for %s is not used yet: the loop converts only types it does not carry as image or file parts); accept only what the model takes, or map a model that takes it",
						name, t, cand.Model, cand.API, strings.Join(refused, ", "), strings.Join(refused, ", "))))
				break // one detail per declared type: the first candidate that cannot
			}
		}
	}
	return out
}
