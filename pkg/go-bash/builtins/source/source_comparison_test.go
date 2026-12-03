package source_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/source"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/source")
}
