package source

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"clara/internal/selected/chat/cloud/composer"
	"clara/internal/selected/devices/cloud"
	"clara/internal/testutil"
	"clara/pkg/model"
)

type containerFixture struct{ device.Containers }

func (containerFixture) References(context.Context, string) ([]composer.Device, error) {
	return []composer.Device{
		{Kind: "container", ID: "one", Name: "Active"},
		{Kind: "container", ID: "two", Name: "Paused", ReadOnly: true},
		{Kind: "container", ID: "three", Name: "Busy", Unavailable: true},
	}, nil
}

func TestSourceListCapabilities(t *testing.T) {
	db, err := testutil.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := &device.Service{DB: db, Containers: containerFixture{}}
	item := List(svc, "one", true)
	for _, tc := range []struct{ input, ids string }{
		{"{}", "local one two three"},
		{`{"query":" PAUSED "}`, "two"},
		{`{"capability":"read"}`, "local one two"},
		{`{"type":"container","capability":"read"}`, "one two"},
		{`{"capability":"write"}`, "local one"},
		{`{"capability":"shell"}`, "one"},
		{`{"capability":"terminal"}`, "one"},
	} {
		result, err := item.Run(t.Context(), model.ToolCall{Input: tc.input})
		var items []source
		if err != nil || result.IsError || json.Unmarshal([]byte(result.Content), &items) != nil {
			t.Fatalf("%s: %s, %v", tc.input, result.Content, err)
		}
		var ids []string
		for _, item := range items {
			ids = append(ids, item.ID)
			if item.Read != (item.ID != "three") || item.Write != (item.ID == "one" || item.ID == "local") || item.Terminal != (item.ID == "one") || item.Shell != item.Terminal {
				t.Fatalf("unexpected capabilities: %+v", item)
			}
		}
		if strings.Join(ids, " ") != tc.ids {
			t.Fatalf("%s got %v, want %s", tc.input, ids, tc.ids)
		}
	}
}
