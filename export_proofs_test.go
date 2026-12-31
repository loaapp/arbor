package arbor

import (
	"testing"

	"github.com/loaapp/arbor/domain"
)

// The proofs' pieces the external (integration) tests use: Postgres's half
// of schema_proofs_unit_test.go.

// RealHistories is every store's history on a driver.
func RealHistories(driver string) []ProofHistory { return realHistories(driver) }

// SynthHistory is the synthetic store's history ms on a driver.
func SynthHistory(driver string, ms []domain.Migration) ProofHistory {
	h := synthHistory(ms)
	h.Driver = driver
	return h
}

// ReadShapes is schema/shapes.
func ReadShapes(t testing.TB) map[string][]byte { return readShapes(t) }

// ShapeWriter writes a golden shape when ARBOR_WRITE_SHAPES is set, else nil.
func ShapeWriter(t testing.TB) func(name string, doc []byte) { return shapeWriter(t) }

// ProofClock is the clock the proofs' runners use.
func ProofClock() domain.Clock { return proofClock{} }

// SchemaMigrations is every store's history in the order it is applied.
func SchemaMigrations() []domain.Migration { return schemaMigrations() }
