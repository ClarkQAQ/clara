package websearch

import (
	"testing"

	"clara/pkg/tool/web"
)

func TestNew(t *testing.T) {
	for _, test := range []struct{ provider, endpoint, key string }{
		{provider: "unknown"},
		{provider: ProviderOpenSERP},
		{provider: ProviderOpenSERP, endpoint: "file:///invalid"},
		{provider: ProviderDeepSeek},
		{provider: ProviderDeepSeek, endpoint: "https://:80", key: "test"},
	} {
		if _, err := New(test.provider, test.endpoint, test.key); err == nil {
			t.Errorf("expected invalid %s configuration to fail", test.provider)
		}
	}
	client, err := New(ProviderDeepSeek, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := client.(*web.DeepSeek); !ok {
		t.Fatalf("unexpected provider %T", client)
	}
}
