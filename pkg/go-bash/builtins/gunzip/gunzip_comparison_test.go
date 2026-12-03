package gunzip_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/gunzip"
	_ "clara/pkg/go-bash/builtins/gzip"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/gunzip")
}
