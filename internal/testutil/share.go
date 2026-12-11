package testutil

import (
	"testing"

	"clara/internal/secret"
)

const SecretsConfigKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

func ShareLinkBox(t testing.TB) *secret.Box {
	t.Helper()
	box, err := secret.New(SecretsConfigKey)
	if err != nil {
		t.Fatal(err)
	}
	return box
}
