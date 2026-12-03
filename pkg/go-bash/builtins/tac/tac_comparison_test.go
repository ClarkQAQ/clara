package tac_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/tac"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/tac")
}
