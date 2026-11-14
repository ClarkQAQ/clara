package rmdir_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/rmdir"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/rmdir")
}
