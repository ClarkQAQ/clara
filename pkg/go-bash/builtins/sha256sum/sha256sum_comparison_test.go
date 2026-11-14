package sha256sum_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/sha256sum"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/sha256sum")
}
