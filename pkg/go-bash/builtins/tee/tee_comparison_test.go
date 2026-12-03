package tee_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/cat"
	_ "clara/pkg/go-bash/builtins/tee"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/tee")
}
