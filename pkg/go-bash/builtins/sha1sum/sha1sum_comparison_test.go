package sha1sum_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/sha1sum"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/sha1sum")
}
