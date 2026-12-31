package coding

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	acp "github.com/coder/acp-go-sdk"
)

func TestACPExecutionStepPreference(t *testing.T) {
	ctx := t.Context()
	server := new(core.ACPServer)
	caps := acp.ClientCapabilities{Meta: map[string]any{wire.Capability: wire.Version, wire.ExecutionCapability: true}}
	if _, err := server.Initialize(ctx, acp.InitializeRequest{ClientCapabilities: caps}); err != nil {
		t.Fatal(err)
	}
	for _, expand := range []bool{false, true} {
		dir := t.TempDir()
		_, host := testHost(t, dir, DemoModel{})
		if expand {
			host.Config.TUI.ExpandSteps = true
		}
		var live sync.Map
		binding, err := host.openACP(ctx, "", dir, nil, false, server, &live)
		if err != nil {
			t.Fatal(err)
		}
		defer binding.Close(ctx)
		call := model.ToolCallContent{ToolName: "shell", ToolCallID: "command"}
		key := wire.Namespace + "expandSteps"
		if got := binding.ToolMeta(call)[key]; got != expand {
			t.Fatalf("running call expandSteps = %v, want %v", got, expand)
		}
		if got := binding.ToolResultMeta(model.ToolResultContent{ToolName: "shell"})[key]; got != false {
			t.Fatalf("completed call expandSteps = %v", got)
		}
		id := binding.Session.ID()
		entry, _ := live.Load(id)
		store := entry.(*acpConversation).chat.Store
		state, err := store.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		state.ActiveRun = "run_steps"
		state.Messages = []model.Message{model.NewUserMessage("run")}
		activity := session.NewToolActivity(call, time.Now())
		request, _ := json.Marshal(wire.Request{SessionID: id})
		for _, status := range []string{"running", "succeeded"} {
			activity.Status = status
			data, _ := json.Marshal(activity)
			state.Revision++
			state.Events = append(state.Events, core.Event{Sequence: state.Revision, Kind: "tool.activity", RunID: state.ActiveRun, Data: data})
			if err := store.Save(ctx, state); err != nil {
				t.Fatal(err)
			}
			result, err := host.acpExtension(ctx, server, &live, wire.Prefix+"session/history", request)
			if err != nil {
				t.Fatal(err)
			}
			history := result.(wire.History)
			if len(history.Activity) != 1 || history.ExpandSteps == nil || *history.ExpandSteps != (expand && status == "running") {
				t.Fatalf("expand=%t status=%s: unexpected history %+v", expand, status, history)
			}
		}
	}
}
