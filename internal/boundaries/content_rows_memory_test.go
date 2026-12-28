package boundaries_test

import mem "github.com/loaapp/arbor/module/memory"

// the memory module's rows (A.5): the note's description and body are sealed,
// its key and the rest are vocabulary (owner D5); a call's request digest is
// sealed at rest (the unkeyed hash of a note's text would confirm a guess of it)
func init() {
	rowStructs = append(rowStructs, mem.Note{}, mem.Write{}, mem.Call{}, mem.Result{})
}
