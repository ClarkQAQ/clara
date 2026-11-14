package yq_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins/yq"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

func TestComparisonFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "../../internal/testdata/fixtures/yq")
}
