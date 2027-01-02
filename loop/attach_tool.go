package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// ToolAttach is the agent's tool for offering a file to the person it talks
// to (docs/2026-12-26-design-attachments.md §8 "Producing").
const ToolAttach = "attach"

// attachTools is attach {ref, name, mime?}: it offers a blob of the agent's
// own session (ws_export's file, a screenshot, an MCP image) through
// domain.OfferBlob, the one path every offer takes, and stages it on the
// agent's next reply entry. The staged list is the agent's own state
// (domain.StateKeyAttach), changed by the call and committed with its
// result, so a retried attempt drops it with everything else the attempt
// did. It is offered where the node keeps blobs and the agent's reply
// reaches the outbox (a root, or an exposed child).
func (r *run) attachTools() []domain.LoopTool {
	if r.e.cfg.Artifacts == nil || (r.agent.ParentID != "" && !domain.IsExposed(r.agent)) {
		return nil
	}
	return []domain.LoopTool{{
		Name: ToolAttach,
		Description: "Offers a file of this conversation (the ref ws_export, a screenshot or a tool's image gave you) to the person, who can download it after your reply: " +
			"it goes on your next reply, under the name you give. Call it, then answer. Use it for a file you made for them, never to show them text you can write in the reply. " +
			"A file of another conversation, one the person uploaded and the platform's own records are refused.",
		Parameters: schema(map[string]any{
			"ref":  map[string]any{"type": "string", "description": "the blob's ref, as the tool that made it answered"},
			"name": map[string]any{"type": "string", "description": "the file name the person sees, such as report.csv"},
			"mime": map[string]any{"type": "string", "description": "the file's media type, when you want it checked against what is stored"},
		}, "ref", "name"),
		Annotations: domain.ToolAnnotations{Idempotent: true},
		Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			var in struct {
				Ref  string `json:"ref"`
				Name string `json:"name"`
				Mime string `json:"mime"`
			}
			if err := json.Unmarshal(args, &in); err != nil || in.Ref == "" {
				return nil, errors.New("attach: ref is required: the blob's ref, as the tool that made the file answered")
			}
			sc, ok := call.(domain.StepCall)
			if !ok {
				return nil, domain.Internal("loop: this call cannot change the agent's state", nil)
			}
			off, err := domain.OfferBlob(ctx, r.e.cfg.Artifacts, r.req.Turn.Session, in.Ref, in.Name)
			if err != nil {
				return nil, err
			}
			if want := domain.NormalMime(in.Mime); in.Mime != "" && want != off.Mime {
				return nil, fmt.Errorf("attach: %s is stored as %s, not %q: leave mime out, or give the stored type", in.Ref, off.Mime, in.Mime)
			}
			err = sc.UpdateState(domain.StateKeyAttach, func(cur json.RawMessage) (json.RawMessage, error) {
				var list []domain.OfferedAttachment
				if len(cur) > 0 {
					_ = json.Unmarshal(cur, &list)
				}
				for i := range list {
					if list[i].Ref == off.Ref {
						list[i] = off // a second offer of a ref renames it
						return json.Marshal(list)
					}
				}
				if len(list) >= domain.MaxMessageAttachments {
					return nil, fmt.Errorf("attach: a reply names at most %d files; answer first", domain.MaxMessageAttachments)
				}
				return json.Marshal(append(list, off))
			})
			if err != nil {
				return nil, err
			}
			return mustJSON(map[string]any{"offered": true, "ref": off.Ref, "name": off.Name, "mime": off.Mime, "bytes": off.Bytes,
				"note": "the person can download it once you reply"}), nil
		},
	}}
}
