package xargs_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/echo"
	_ "clara-cloud/pkg/go-bash/builtins/xargs"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/xargs")
}
