package xargs_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/echo"
	_ "clara/pkg/go-bash/builtins/xargs"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/xargs")
}
