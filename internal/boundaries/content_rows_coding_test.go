package boundaries_test

import (
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
)

// The coding module's stored rows (wave C7, A.5): TestEveryRowFieldIsClassed
// holds every field of them to a content class.
func init() {
	rowStructs = append(rowStructs, coding.Workspace{}, coding.HostPlacement{}, coding.LeftOut{}, coding.Placed{},
		coding.CallRecord{}, coding.OwedDestroy{}, host.Wait{})
}
