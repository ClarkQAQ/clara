package uniq_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/uniq"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/uniq")
}
