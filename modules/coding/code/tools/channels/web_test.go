package channels

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestCloudFetchCanBeDisabledIndependently(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var catalog appwire.CloudTools
		for _, name := range []string{"clara__web__search", "clara__web__fetch"} {
			info := model.ToolInfo{Name: name, Description: "fixture", InputSchema: map[string]any{"type": "object"}, Effect: tool.EffectRead}
			catalog.Tools = append(catalog.Tools, appwire.CloudTool{Info: info, OutputSchema: tool.TextSchema()})
		}
		_ = json.NewEncoder(w).Encode(catalog)
	}))
	defer cloud.Close()
	cfg := login(t, t.TempDir(), cloud.URL, "one")
	for _, tc := range []struct {
		raw           string
		search, fetch bool
	}{
		{`{}`, true, true},
		{`{"fetch_enabled":false}`, true, false},
		{`{"enabled":false}`, false, false},
	} {
		var web setting.WebSearch
		if err := json.Unmarshal([]byte(tc.raw), &web); err != nil {
			t.Fatal(err)
		}
		cfg.Tools.WebSearch = web
		cat, err := New(t.Context(), cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		items := cat.Tools(nil, true)
		if (find(items, "clara__web__fetch") != nil) != tc.fetch || (find(items, "clara__web__search") != nil) != tc.search {
			t.Errorf("wrong tools for %s", tc.raw)
		}
	}
}
