package zcat_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/gzip"
	_ "clara/pkg/go-bash/builtins/zcat"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/zcat")
}
