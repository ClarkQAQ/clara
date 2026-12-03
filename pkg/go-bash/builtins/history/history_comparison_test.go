package history_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/history"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/history")
}
