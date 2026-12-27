// Package statetest is what tests of a node that seals nothing use to name
// a state: the digest a step's note records under domain.PlainDigester
// (the SHA-256 of the state's canonical JSON), and the note that says it.
// A test of a sealing node asks its own Digester through domain.StateHasher.
package statetest

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// Hasher is the state hasher of a node that seals nothing.
func Hasher() domain.StateHasher {
	return domain.StateHasher{Digester: domain.PlainDigester{}, Scope: domain.AppScope("statetest")}
}

// Hash is the plain digest of state.
func Hash(state json.RawMessage) string {
	h, err := Hasher().Hash(context.Background(), state)
	if err != nil {
		panic(err)
	}
	return h
}

// Note is the NoteState note of a step committing state over a state whose
// digest was before ("" for none).
func Note(state json.RawMessage, before string) domain.Note {
	return domain.StateNoteOf(Hash(state), before)
}
