package alias_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/alias"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/alias")
}
