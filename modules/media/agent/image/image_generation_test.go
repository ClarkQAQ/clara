package image_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/channels/cloud/tools"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/observability/cloud"
	"clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/tool/media"
)

func TestImageToolSavesAndBills(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sd-private" || r.URL.Path != "/v1/images/generations" {
			t.Error("missing sd.cpp credential or wrong URL")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"b64_json": buf.Bytes()}}})
	}))
	defer upstream.Close()
	ctx := t.Context()
	s := agenttest.New(t)
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Image, Provider: "sdcpp", Endpoint: upstream.URL + "/v1", Price: "0.03", Secret: "sd-private"})
	chat := agenttest.OrdinaryTest(t, s)
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary", Conversation: chat.ID}}
	items, _, err := s.Tools.PrepareTools(ctx, &j)
	if err != nil {
		t.Fatal(err)
	}
	const input = `{"prompt":"tree"}`
	result, err := agenttest.KnowledgeFixtureTool(t, items, media.ImageName).Run(ctx, model.ToolCall{Input: input})
	if err != nil || result.IsError || !strings.HasPrefix(result.Content, "local://") {
		t.Fatalf("missing generated path: %+v, %v", result, err)
	}
	log, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("image")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var usage requestlog.Usage
	if json.Unmarshal(log.Usage, &usage) != nil || usage.Unit != "image" || usage.Quantity == nil || *usage.Quantity != 1 || log.Amount == nil || *log.Amount != "0.03" {
		t.Fatalf("image charge: %+v", log)
	}
	catalog, err := s.Media.Tools(ctx, "one")
	if err != nil || !catalog.Image {
		t.Fatalf("image not discovered: %v", err)
	}
	raw, _ := json.Marshal(catalog)
	if bytes.Contains(raw, []byte(upstream.URL)) || bytes.Contains(raw, []byte("sd-private")) {
		t.Fatal("private channel metadata leaked")
	}
	desktop, err := s.Media.Call(ctx, "one", appwire.ChannelCall{Name: media.ImageName, Input: json.RawMessage(input)})
	if err != nil || !bytes.Equal(desktop.File, buf.Bytes()) {
		t.Fatalf("desktop image: %v", err)
	}
}
