package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/pkg/util/httputil"
)

const testAPIKey = "deepseek-test-key"

func TestOpenSERPSearch(t *testing.T) {
	client := testClient(t, "openserp", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/prefix/mega/search" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected request: %s %s, authorization = %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		if len(query) != 4 || query.Get("text") != "文档 & guide" || query.Get("limit") != "2" || query.Get("format") != "json" || query.Get("features") != "false" {
			t.Errorf("unexpected query: %v", query)
		}
		_, _ = io.WriteString(w, `{
			"meta": {"engines_failed": ["bing"]},
			"results": [
				{"type":"ad","url":"https://example.com/ad"},
				{"type":"organic","title":" First ","url":" https://example.com/1 ","snippet":" One ","engine":"google"},
				{"type":"organic","url":" "},
				{"type":"organic","title":"Second","url":"https://example.com/2","snippet":"Two","engine":"duckduckgo"},
				{"type":"organic","title":"Third","url":"https://example.com/3"}
			]
		}`)
	})
	got, err := client.Search(t.Context(), Request{Query: "  文档 & guide ", Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	want := Response{
		Results: []SearchResult{
			{Title: "First", URL: "https://example.com/1", Summary: "One", SiteName: "google"},
			{Title: "Second", URL: "https://example.com/2", Summary: "Two", SiteName: "duckduckgo"},
		},
		FailedEngines: []string{"bing"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Search: got %+v, want %+v", got, want)
	}
}

func TestDeepSeekSearch(t *testing.T) {
	client := testClient(t, "deepseek", func(w http.ResponseWriter, r *http.Request) {
		checkPost(t, r, "/prefix/v1/tools/search", "Bearer "+testAPIKey, map[string]any{
			"query": "文档 site:example.com", "count": float64(2), "need_content": false,
		})
		_, _ = io.WriteString(w, `{
			"results": [
				{"title":" Docs ","url":" https://example.com/1 ","summary":" Long ","snippet":"Short","site_name":" Example ","date":"2026-11-01T00:00:00Z","rerank_score":0,"authority":0},
				{"title":"Uncitable","url":" "},
				{"title":"Example","url":"https://example.com/2","summary":" ","snippet":" Short ","site_name":null,"date":null},
				{"title":"Extra","url":"https://example.com/3"}
			]
		}`)
	})
	got, err := client.Search(t.Context(), Request{Query: " 文档 site:example.com ", Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	authority := 0
	want := []SearchResult{
		{Title: "Docs", URL: "https://example.com/1", Summary: "Long", SiteName: "Example", Date: "2026-11-01T00:00:00Z", ScoreReported: true, Authority: &authority},
		{Title: "Example", URL: "https://example.com/2", Summary: "Short"},
	}
	if !reflect.DeepEqual(got.Results, want) || len(got.FailedEngines) != 0 {
		t.Errorf("Search: got %+v, want items %+v", got, want)
	}
}

func TestFetch(t *testing.T) {
	for _, test := range []struct {
		provider string
		path     string
		auth     string
		field    string
	}{
		{"openserp", "/prefix/extract", "", "markdown"},
		{"deepseek", "/prefix/v1/tools/fetch", "Bearer " + testAPIKey, "content"},
	} {
		t.Run(test.provider, func(t *testing.T) {
			const link = "https://example.com/docs?lang=zh"
			client := testClient(t, test.provider, func(w http.ResponseWriter, r *http.Request) {
				checkPost(t, r, test.path, test.auth, map[string]any{"url": link})
				_, _ = fmt.Fprintf(w, `{"title":" Docs ","%s":"\n# 文档\n", "text":"ignored"}`, test.field)
			})
			got, err := client.Fetch(t.Context(), " "+link+" ")
			want := Page{Title: "Docs", URL: link, Content: "# 文档"}
			if err != nil || got != want {
				t.Errorf("Fetch: got %+v, error %v; want %+v", got, err, want)
			}
		})
	}
}

func TestFetchBeyondLegacyLimits(t *testing.T) {
	content := strings.Repeat("x", 9<<20) + "tail"
	for _, provider := range []string{"openserp", "deepseek"} {
		var calls atomic.Int32
		client := testClient(t, provider, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			field := "content"
			if provider == "openserp" {
				field = "markdown"
			}
			fmt.Fprintf(w, `{"%s":"%s"}`, field, content)
		})
		got, err := client.Fetch(t.Context(), "https://example.org/page")
		if err != nil || got.Content != content || calls.Load() != 1 {
			t.Fatalf("%s: bytes=%d calls=%d err=%v", provider, len(got.Content), calls.Load(), err)
		}
	}
}

func TestClientRejectsInvalidInputLocally(t *testing.T) {
	client := testClient(t, "openserp", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("invalid input reached the provider")
		w.WriteHeader(http.StatusBadRequest)
	})
	for _, query := range []string{"  ", strings.Repeat("界", MaxWebQueryRunes+1)} {
		if _, err := client.Search(t.Context(), Request{Query: query, Count: 10}); err == nil {
			t.Errorf("Search accepted query %q", query)
		}
	}
	for _, rawURL := range []string{
		"", "file:///tmp/example", "https:///missing-host", "https://:80", "https://user:secret@example.com", "https://example.com/" + strings.Repeat("界", 8192/3+1),
	} {
		if _, err := client.Fetch(t.Context(), rawURL); err == nil {
			t.Errorf("Fetch accepted URL %q", rawURL)
		}
	}
}

func TestSearchRequiresResultsArray(t *testing.T) {
	for _, provider := range []string{"openserp", "deepseek"} {
		for _, test := range []struct {
			body  string
			empty bool
		}{
			{body: `{}`},
			{body: `null`},
			{body: `{"results":null}`},
			{body: `{"results":[]}`, empty: true},
		} {
			t.Run(provider+"/"+test.body, func(t *testing.T) {
				client := testClient(t, provider, func(w http.ResponseWriter, _ *http.Request) {
					_, _ = io.WriteString(w, test.body)
				})
				results, err := client.Search(t.Context(), Request{Query: "test", Count: webSearchDefaultCount})
				if test.empty {
					if err != nil || len(results.Results) != 0 {
						t.Errorf("Search: got %+v, error %v; want empty results", results, err)
					}
				} else if err == nil || !strings.Contains(err.Error(), "did not contain a results array") {
					t.Errorf("Search: got error %v for a missing results array", err)
				}
			})
		}
	}
}

func TestProviderErrorsAndRetries(t *testing.T) {
	for _, test := range []struct {
		provider string
		status   int
		attempts int32
	}{
		{"deepseek", 408, 2},
		{"deepseek", 429, 2},
		{"deepseek", 502, 2},
		{"deepseek", 401, 1},
		{"deepseek", 402, 1},
		{"openserp", 429, 1},
		{"openserp", 502, 1},
	} {
		t.Run(fmt.Sprintf("%s-%d", test.provider, test.status), func(t *testing.T) {
			var calls atomic.Int32
			client := testClient(t, test.provider, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(test.status)
				if test.provider == "deepseek" {
					_, _ = fmt.Fprintf(w, `{"error":{"message":"service failure: %s"}}`, testAPIKey)
					return
				}
				_, _ = io.WriteString(w, `{"error":"all_engines_failed","message":"service failure"}`)
			})
			_, err := client.Search(t.Context(), Request{Query: "test", Count: webSearchDefaultCount})
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d: service failure", test.status)) || strings.Contains(err.Error(), testAPIKey) {
				t.Errorf("Search: got unexpected error %v", err)
			}
			if calls.Load() != test.attempts {
				t.Errorf("attempts: got %d, want %d", calls.Load(), test.attempts)
			}
		})
	}
}

func TestDeepSeekFetchCanRecoverAfterRetry(t *testing.T) {
	var calls atomic.Int32
	client := testClient(t, "deepseek", func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"title":"Docs","content":"# Docs"}`)
	})
	page, err := client.Fetch(t.Context(), "https://example.com")
	if err != nil || page.Content != "# Docs" || calls.Load() != 2 {
		t.Errorf("Fetch: got %+v, error %v, attempts %d", page, err, calls.Load())
	}
}

func TestDeepSeekCancellationDuringRetry(t *testing.T) {
	var calls atomic.Int32
	client := testClient(t, "deepseek", func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err := client.Search(ctx, Request{Query: "test", Count: 10})
	if !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 1 {
		t.Errorf("Search: got error %v and %d attempts", err, calls.Load())
	}
}

func TestRetryWait(t *testing.T) {
	if got := webRetryWait(""); got != 200*time.Millisecond {
		t.Errorf("default: got %s, want 200ms", got)
	}
	if got := webRetryWait("18446744073709551615"); got != 5*time.Second {
		t.Errorf("capped integer: got %s, want 5s", got)
	}
	if got := webRetryWait(time.Now().Add(time.Minute).UTC().Format(http.TimeFormat)); got != 5*time.Second {
		t.Errorf("capped date: got %s, want 5s", got)
	}
}

func TestFetchRejectsInvalidResponses(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{"empty markdown", `{"title":"Docs","markdown":" "}`, "no Markdown content"},
		{"malformed JSON", "not JSON", "not valid JSON"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := testClient(t, "openserp", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, test.body)
			})
			if _, err := client.Fetch(t.Context(), "https://example.com"); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Fetch: got error %v, want %q", err, test.want)
			}
		})
	}
}

func testClient(t *testing.T, provider string, handler http.HandlerFunc) interface {
	Searcher
	Fetcher
} {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	baseURL := server.URL + "/prefix/"
	if provider == "deepseek" {
		client, err := NewDeepSeek(DeepSeekConfig{BaseURL: baseURL, APIKey: testAPIKey, ResponseLimit: 10 << 20})
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	client, err := NewOpenSERP(OpenSERPConfig{BaseURL: baseURL})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func checkPost(t *testing.T, r *http.Request, path, authorization string, input map[string]any) {
	t.Helper()
	if r.Method != http.MethodPost || r.URL.Path != path || r.Header.Get("Authorization") != authorization || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("unexpected request: %s %s, authorization = %q, content type = %q", r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"))
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, input) {
		t.Errorf("request body: got %v, error %v; want %v", body, err, input)
	}
}

func TestWebProviderUsesCallerDeadline(t *testing.T) {
	provider, err := newWebProvider("https://example.test", nil, 1024)
	if err != nil {
		t.Fatal(err)
	}
	client, ok := provider.http.(*http.Client)
	if !ok || client.Timeout != 0 {
		t.Fatalf("unexpected web client timeout: %+v", provider.http)
	}
	if client.Transport != httputil.Transport() {
		t.Fatal("transport would cut short the caller deadline")
	}
	custom := &http.Client{Timeout: 31 * time.Minute}
	provider, err = newWebProvider("https://example.test", custom, 1024)
	if err != nil || provider.http != custom {
		t.Fatalf("provider replaced explicit HTTP client: %v", err)
	}
}
