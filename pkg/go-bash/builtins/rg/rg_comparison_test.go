package rg_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/rg"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/rg")
}
