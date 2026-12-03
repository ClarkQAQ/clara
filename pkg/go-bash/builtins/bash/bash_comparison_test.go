package bash_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/bash"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/bash")
}
