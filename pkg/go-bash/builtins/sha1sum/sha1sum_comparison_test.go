package sha1sum_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/sha1sum"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/sha1sum")
}
