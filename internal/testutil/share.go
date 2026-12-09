package testutil

import (
	"encoding/base64"
	"testing"

	"clara/internal/secret"
)

func ShareLinkBox(t testing.TB) *secret.Box {
	t.Helper()
	box, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return box
}
