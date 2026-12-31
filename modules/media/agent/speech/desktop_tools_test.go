package speech_test

import (
	"testing"
	"time"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/channels/cloud/tools"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil/toolfixture"
	"clara/pkg/tool/media"
	"clara/pkg/tool/ocr"
)

func TestChannelTimeoutsReachAgentAndDesktop(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	settings, err := runtimesettings.Open(ctx, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	actor := audit.Actor{Identity: "one"}
	_, err = settings.Update(ctx, actor, settings.Current().Revision, func(next *runtimesettings.Values) error {
		next.Overrides.ToolTimeout = 17 * time.Second
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.Settings = settings
	mcp, _ := agenttest.McpFixture(t, false)
	mcp.Limits.MCPTimeout = 4 * time.Minute
	for _, ch := range []toolchannel.Channel{
		mcp,
		{Kind: toolchannel.Search, Provider: "deepseek", FetchEnabled: true, Limits: runtimesettings.ToolLimits{WebTimeout: 2 * time.Minute}},
		{Kind: toolchannel.ASR, Provider: "deepseek", Limits: runtimesettings.ToolLimits{ASRTimeout: 25 * time.Minute}},
		{Kind: toolchannel.Document, Provider: "deepseek", Limits: runtimesettings.ToolLimits{OCRTimeout: 19 * time.Minute}},
		{Kind: toolchannel.Speech, Provider: "deepseek", Limits: runtimesettings.ToolLimits{SpeechTimeout: 3 * time.Second}},
		{Kind: toolchannel.Image, Provider: "sdcpp", Endpoint: "https://example.test"},
	} {
		s.ToolChannels = toolfixture.Enable(t, s.DB, ch)
	}
	s.ToolChannels.Settings = settings
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}
	items, _, err := s.Tools.PrepareTools(ctx, &j)
	if err != nil {
		t.Fatal(err)
	}
	defer j.MCP.Close()
	catalog, err := s.Media.Tools(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if catalog.ASRTimeout != 25*time.Minute || catalog.SpeechTimeout != 3*time.Second || catalog.ImageTimeout != 17*time.Second || catalog.OCRTimeout != 19*time.Minute {
		t.Fatalf("unexpected desktop media deadlines: ASR=%s speech=%s image=%s OCR=%s", catalog.ASRTimeout, catalog.SpeechTimeout, catalog.ImageTimeout, catalog.OCRTimeout)
	}
	want := map[string]time.Duration{
		media.ASRName: catalog.ASRTimeout, media.SpeechName: catalog.SpeechTimeout,
		media.ImageName: catalog.ImageTimeout, ocr.ToolName: catalog.OCRTimeout,
	}
	if len(catalog.Tools) < 3 {
		t.Fatal("missing web or MCP tools")
	}
	for _, item := range catalog.Tools {
		timeout := 2 * time.Minute
		if item.Server != "" {
			timeout = 4 * time.Minute
		}
		if item.Info.Timeout != timeout {
			t.Errorf("desktop %s deadline = %s, want %s", item.Info.Name, item.Info.Timeout, timeout)
		}
		want[item.Info.Name] = timeout
	}
	for name, timeout := range want {
		if got := agenttest.KnowledgeFixtureTool(t, items, name).Info().Timeout; got != timeout {
			t.Errorf("Agent %s deadline = %s, want %s", name, got, timeout)
		}
	}
	ch, err := s.ToolChannels.Resolve(ctx, "one", toolchannel.Speech)
	if err != nil {
		t.Fatal(err)
	}
	ch.Limits.SpeechTimeout = 0
	saved, err := s.ToolChannels.Put(ctx, actor, ch, nil)
	if err != nil || saved.Limits.SpeechTimeout != 0 || saved.Voice.RequestTimeout != 0 {
		t.Fatalf("failed to reset speech timeout: %+v, %v", saved.Limits, err)
	}
	catalog, err = s.Media.Tools(ctx, "one")
	if err != nil || catalog.SpeechTimeout != 17*time.Second {
		t.Fatalf("inherited speech deadline = %s, %v", catalog.SpeechTimeout, err)
	}
}
