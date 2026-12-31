package relay

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/testutil"
)

func TestModelDiscoveryUsesDraftAndSavedCredentials(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	root, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	service, err := New(root, auth.Service{DB: root}, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/openai/v1/models" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Custom auth" {
			t.Errorf("wrong discovery request: %s %s %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
			w.WriteHeader(401)
			return
		}
		_, _ = io.WriteString(w, strings.Repeat(" ", 2<<20))
		_, _ = io.WriteString(w, `{"data":[{"id":"beta"},{"id":"alpha"},{"id":"beta"},{"id":""}]}`)
	}))
	defer upstream.Close()
	key, header := "upstream-key", "Custom auth"
	draft := func() Channel {
		return Channel{Name: "test", Endpoint: upstream.URL + "/openai/v1/", Protocols: []string{"responses"},
			Models: []string{"alpha"}, Keys: []Key{{Name: "Primary", Enabled: true, Secret: &key}}, Headers: []Header{{Name: "authorization", Value: &header}},
		}
	}
	check := func(channel Channel) {
		t.Helper()
		values, err := service.DiscoverModels(ctx, channel)
		if err != nil || !slices.Equal(values, []string{"alpha", "beta"}) {
			t.Fatalf("models %v: %v", values, err)
		}
	}
	check(draft())
	stored, err := service.PutChannel(ctx, audit.Actor{}, draft())
	if err != nil {
		t.Fatal(err)
	}
	check(stored)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("used saved secrets on a different origin or followed a redirect")
	}))
	defer other.Close()
	stored.Endpoint = other.URL
	if _, err := service.DiscoverModels(ctx, stored); !errors.Is(err, ErrDiscovery) {
		t.Fatalf("changed host: %v", err)
	}
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	unsaved := draft()
	unsaved.Endpoint = redirect.URL
	if _, err := service.DiscoverModels(ctx, unsaved); !errors.Is(err, ErrDiscovery) {
		t.Fatalf("redirect: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("discovery calls: %d", hits.Load())
	}
}
