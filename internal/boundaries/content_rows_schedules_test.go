package boundaries_test

import "github.com/loaapp/arbor/module/schedules"

// the schedules module's rows: the error texts are sealed (module/schedules/sealed)
func init() { rowStructs = append(rowStructs, schedules.Run{}, schedules.Firing{}) }
