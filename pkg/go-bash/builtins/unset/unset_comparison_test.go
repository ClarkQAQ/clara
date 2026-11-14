package unset_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/unset"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/unset")
}
