package boundaries_test

import "github.com/loaapp/arbor/module/artifacts"

// the artifacts module's row: a version's patch is sealed (module/artifacts/sealed)
func init() { rowStructs = append(rowStructs, artifacts.Version{}) }
