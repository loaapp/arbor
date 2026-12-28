package boundaries_test

import "github.com/loaapp/arbor/module/quality"

// The quality module's stored documents (docs/2026-12-26-design-content-
// encryption.md Appendix A.5, wave C7): a case, a run, a replay, a grade and
// a match are each classed field by field. clear is the head a store reads
// (module/quality/sealed.*Head); seal is what only the sealed whole holds
// (or, for a run's summary, error and resolutions, what is also sealed
// where it stands, so a store applies an update to it unread). The sealed
// package's own test holds the tags to its head lists.
func init() {
	rowStructs = append(rowStructs, quality.Case{}, quality.Run{}, quality.Replay{}, quality.Grade{}, quality.Match{})
}
