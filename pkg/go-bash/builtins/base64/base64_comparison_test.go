package base64_test

import (
	"testing"

	_ "clara/pkg/go-bash/builtins/base64"
	"clara/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/base64")
}
