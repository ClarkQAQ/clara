package base64_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/base64"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/base64")
}
