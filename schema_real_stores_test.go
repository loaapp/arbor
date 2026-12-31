package arbor_test

import "testing"

func TestRealStoreVersionsSQLite(t *testing.T) {
	runRealStoreScenarios(t, sqliteVersionDB, true)
}
