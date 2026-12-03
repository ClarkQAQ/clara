package sqlite3_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/sqlite3"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/sqlite3-stub")
}
