package loop

import (
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// A tool's result may carry parts (domain.ToolResultParts, the coding
// module's browser screenshot, the artifacts module's read of an attached
// image or PDF): its item's output is the parts, an image or a file by its
// artifact's handle, so the journal and the ledger keep only the handle. What
// the model is handed of the handle is decided on each call by
// resolveAttachments (attach.go): the bytes on the turn the result was
// produced in, one index line after it.

// resultItem is a call's result item: parts when the result is parts, its
// text otherwise.
func resultItem(callID, name string, raw json.RawMessage) domain.Item {
	if parts, ok := domain.ToolResultParts(raw); ok {
		return domain.FunctionResultParts(callID, name, parts)
	}
	return domain.FunctionResult(callID, name, resultText(raw))
}
