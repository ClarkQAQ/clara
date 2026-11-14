package md5sum_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/md5sum"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/md5sum")
}
