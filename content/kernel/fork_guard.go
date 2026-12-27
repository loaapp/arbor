package kernel

import "github.com/loaapp/arbor/domain"

// UnsafeAllowFork lets a sealing store fork and import, as wave C4 will, with
// the ids inside sealed values left as the origin had them. The contract
// runs use it for every scenario C4 does not wait on; only tests call it,
// and the root never does.
func UnsafeAllowFork(s domain.CoordinationStore) domain.CoordinationStore {
	if k, ok := s.(*Store); ok {
		k.forkSealed = true
	}
	return s
}
