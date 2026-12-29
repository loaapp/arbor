package ephemeral_test

import (
	"fmt"
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// BenchmarkDeltaAppend is one token fragment on the delta stream, on the
// memory store: plain, sealed with the scope looked up per call (the generic
// path: a session row read each time) and sealed with the turn's scope
// stated (the path the runtime takes: AppendStreamIn). The Redis append the
// codec sits in front of is tens of microseconds.
func BenchmarkDeltaAppend(b *testing.B) {
	key := domain.DeltaStreamKey("s1", "a1")
	opts := domain.AppendOpts{MaxLen: 1000}
	fields := func(i int) map[string]string {
		return map[string]string{"text": fmt.Sprintf(" token%d", i%100), "epoch": "1"}
	}
	b.Run("plain", func(b *testing.B) {
		s := memory.NewEphemeralStore()
		for i := 0; i < b.N; i++ {
			if _, err := s.AppendStream(ctx, key, nil, fields(i), opts, t0); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("sealed, scope per call", func(b *testing.B) {
		s := newRig(&testing.T{}, nil).wrapped(memory.NewEphemeralStore())
		for i := 0; i < b.N; i++ {
			if _, err := s.AppendStream(ctx, key, nil, fields(i), opts, t0); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("sealed, scope stated", func(b *testing.B) {
		s := newRig(&testing.T{}, nil).wrapped(memory.NewEphemeralStore())
		scope, err := s.SessionScope(ctx, "s1")
		if err != nil {
			b.Fatal(err)
		}
		for i := 0; i < b.N; i++ {
			if _, err := s.AppendStreamIn(ctx, scope, key, nil, fields(i), opts, t0); err != nil {
				b.Fatal(err)
			}
		}
	})
}
