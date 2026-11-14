package zcat_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/gzip"
	_ "clara-cloud/pkg/go-bash/builtins/zcat"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/zcat")
}
