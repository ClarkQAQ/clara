package relay

import (
	"errors"
	"fmt"
	"testing"
)

func TestDiscoveredOptionsPageAndOwner(t *testing.T) {
	var service Service
	t.Cleanup(service.Close)
	ctx := t.Context()
	models := make([]string, 130)
	for i := range models {
		models[i] = fmt.Sprintf("fixture-%03d", i)
	}
	key := service.RememberDiscovery("owner", models)
	models[1] = "changed after saving"
	first, total, err := service.RoutingOptions(ctx, "owner", "discovery", key, "", 1000, 0, []string{"fixture-000"})
	if err != nil || total != 129 || len(first) != 100 || first[0].Value != "fixture-001" {
		t.Fatalf("first page: %d %d %v", len(first), total, err)
	}
	last, total, err := service.RoutingOptions(ctx, "owner", "discovery", key, "", 100, 100, []string{"fixture-000"})
	if err != nil || total != 129 || len(last) != 29 || last[0].Value != "fixture-101" {
		t.Fatalf("last page: %d %d %v", len(last), total, err)
	}
	matches, total, err := service.RoutingOptions(ctx, "owner", "discovery", key, "FIXTURE-12", 30, 0, nil)
	if err != nil || total != 10 || len(matches) != 10 {
		t.Fatalf("search: %d %d %v", len(matches), total, err)
	}
	if _, _, err := service.RoutingOptions(ctx, "another", "discovery", key, "", 30, 0, nil); !errors.Is(err, ErrCatalogExpired) {
		t.Fatalf("catalog leaked to another account: %v", err)
	}
}
