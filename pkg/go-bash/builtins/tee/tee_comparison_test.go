package tee_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/cat"
	_ "clara-cloud/pkg/go-bash/builtins/tee"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/tee")
}
