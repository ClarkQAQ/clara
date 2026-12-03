package websearch

import (
	"strings"
	"testing"

	"clara/pkg/tool"
)

const testAPIKey = "deepseek-test-key"

func TestNew(t *testing.T) {
	if client, err := New(Config{Provider: " "}); client != nil || err != nil {
		t.Fatalf("disabled web search: client = %v, error = %v", client, err)
	}
	for _, test := range []struct {
		config Config
		want   string
	}{
		{Config{Provider: "unknown"}, "WEB_SEARCH_PROVIDER"},
		{Config{Provider: ProviderOpenSERP}, "WEB_SEARCH_OPENSERP_BASE_URL"},
		{Config{Provider: ProviderOpenSERP, OpenSERPBaseURL: "file:///invalid"}, "WEB_SEARCH_OPENSERP_BASE_URL"},
		{Config{Provider: ProviderDeepSeek}, "WEB_SEARCH_DEEPSEEK_API_KEY"},
		{Config{Provider: ProviderDeepSeek, DeepSeekBaseURL: "https://:80", DeepSeekAPIKey: testAPIKey}, "WEB_SEARCH_DEEPSEEK_API_BASE_URL"},
	} {
		if client, err := New(test.config); client != nil || err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("New(%s): client = %v, error = %v; want %s", test.config.Provider, client, err, test.want)
		}
	}
	client, err := New(Config{Provider: " DEEPSEEK ", DeepSeekAPIKey: testAPIKey})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := client.Search.Provider.(*tool.DeepSeek); !ok {
		t.Fatalf("unexpected provider %T", client.Search.Provider)
	}
}
