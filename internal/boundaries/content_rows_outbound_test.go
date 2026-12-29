package boundaries_test

import "github.com/loaapp/arbor/module/outbound"

// The outbound module's stored rows (wave C7, A.5): TestEveryRowFieldIsClassed
// holds every field of them to a content class.
func init() {
	rowStructs = append(rowStructs, outbound.Cursor{}, outbound.Attempt{}, outbound.DeadLetterGroup{})
}
