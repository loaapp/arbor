//go:build integration

package skew_test

import (
	"testing"

	"github.com/loaapp/arbor/store/integtest"
)

// pgAdminURL is the embedded Postgres this package's tests make their
// databases on, one server per package (store/integtest).
var pgAdminURL string

func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { pgAdminURL = url })
}
