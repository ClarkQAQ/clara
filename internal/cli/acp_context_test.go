package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	wire "clara/pkg/appwire"
	sdk "github.com/coder/acp-go-sdk"
)

type acpContextClient struct{ sdk.Client }

func (acpContextClient) SessionUpdate(context.Context, sdk.SessionNotification) error { return nil }

type modelChangeClient struct {
	acpContextClient
	changes chan any
}

func (c modelChangeClient) SessionUpdate(_ context.Context, n sdk.SessionNotification) error {
	if info := n.Update.SessionInfoUpdate; info != nil && info.Meta[wire.ModelChangeKey] != nil {
		select {
		case c.changes <- info.Meta[wire.ModelChangeKey]:
		default:
		}
	}
	return nil
}

func TestACPConversationSearchContextAndFold(t *testing.T) {
	t.Run("message history", func(t *testing.T) { testACPHistory(t, true) })
	t.Run("without message history", func(t *testing.T) { testACPHistory(t, false) })
}

func testACPHistory(t *testing.T, messageHistory bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "acp", "--demo")
	cmd.Env = append(os.Environ(), childEnv+"=1", "CLARA_CODE_HOME="+t.TempDir())
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = input.Close()
		cancel()
		_ = cmd.Wait()
	}()

	updates := modelChangeClient{changes: make(chan any, 1)}
	client := sdk.NewClientSideConnection(updates, input, output)
	capabilities := map[string]any{wire.Capability: wire.Version, wire.PendingCapability: true}
	if messageHistory {
		capabilities[wire.MessageCapability] = true
	}
	initialize, err := client.Initialize(ctx, sdk.InitializeRequest{
		ProtocolVersion:    sdk.ProtocolVersionNumber,
		ClientCapabilities: sdk.ClientCapabilities{Meta: capabilities},
	})
	if err != nil || initialize.AgentCapabilities.Meta[wire.Capability] != float64(wire.Version) ||
		initialize.AgentCapabilities.Meta[wire.MessageCapability] != true || initialize.AgentCapabilities.Meta[wire.PendingCapability] != true {
		t.Fatalf("ACP extension negotiation: %+v, %v", initialize, err)
	}
	cwd := t.TempDir()
	rules := strings.Repeat("Keep the project instructions.\n", 1200) + "End of the project instructions."
	if err := os.WriteFile(filepath.Join(cwd, "AGENTS.md"), []byte(rules), 0600); err != nil {
		t.Fatal(err)
	}
	session, err := client.NewSession(ctx, sdk.NewSessionRequest{
		Cwd: cwd, McpServers: []sdk.McpServer{},
	})
	if err != nil || session.SessionId == "" {
		t.Fatalf("ACP session: %+v, %v", session, err)
	}
	req := wire.Request{SessionID: string(session.SessionId)}
	prompt := func(text string) {
		t.Helper()
		result, err := client.Prompt(ctx, sdk.PromptRequest{
			SessionId: session.SessionId, Prompt: []sdk.ContentBlock{sdk.TextBlock(text)},
		})
		if err != nil || result.StopReason != sdk.StopReasonEndTurn {
			t.Fatalf("prompt %q: %+v, %v", text, result, err)
		}
	}
	extension := func(method string, params wire.Request, result any) {
		t.Helper()
		body, err := client.CallExtension(ctx, wire.Prefix+method, params)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if result != nil {
			if err := json.Unmarshal(body, result); err != nil {
				t.Fatalf("%s: decode response: %v", method, err)
			}
		}
	}

	const first = "Remember the archive marker 历史验证"
	const second = "Keep this recent exchange"
	prompt(first)
	prompt(second)
	search := req
	search.Search = wire.SearchQuery{Query: "历史验证"}
	if !messageHistory {
		for _, method := range []string{"session/search", "session/message"} {
			_, err := client.CallExtension(ctx, wire.Prefix+method, search)
			var rpc *sdk.RequestError
			if !errors.As(err, &rpc) || rpc.Code != sdk.NewMethodNotFound(method).Code {
				t.Fatalf("%s without message history: %v", method, err)
			}
		}
		extension("session/fold", req, nil)
		var snapshot wire.ContextSnapshot
		extension("session/context", req, &snapshot)
		if len(snapshot.History) == 0 {
			t.Fatal("missing context after fold")
		}
		if _, err := client.CloseSession(ctx, sdk.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
			t.Fatal(err)
		}
		return
	}
	var hits wire.SearchPage
	extension("session/search", search, &hits)
	if len(hits.Matches) != 1 {
		t.Fatalf("search results: %+v", hits)
	}
	match := hits.Matches[0]
	if match.SessionID != req.SessionID || match.TurnID == "" || match.Role != "user" || match.Snippet != first {
		t.Fatalf("search match: %+v", match)
	}

	hasText := func(snapshot wire.ContextSnapshot, text string) bool {
		return slices.ContainsFunc(snapshot.History, func(message wire.ContextMessage) bool {
			return strings.Contains(message.Text, text)
		})
	}
	var before wire.ContextSnapshot
	extension("session/context", req, &before)
	if before.Model != "demo" || before.Mode != "execute" || before.Tokens.InputTokens <= 0 || len(before.Prompt) == 0 ||
		!hasText(before, first) || !hasText(before, second) {
		t.Fatalf("unexpected context before fold: model=%q mode=%q tokens=%+v history=%+v", before.Model, before.Mode, before.Tokens, before.History)
	}
	if !slices.ContainsFunc(before.Prompt, func(message wire.ContextMessage) bool {
		return strings.Contains(message.Text, rules)
	}) {
		t.Fatal("context snapshot did not include the complete project instructions")
	}
	if !slices.ContainsFunc(before.PromptSections, func(section wire.ContextPrompt) bool {
		return section.Group == "workspace" && section.Role == "user" && strings.Contains(section.Text, rules)
	}) || len(before.Injections) == 0 || before.Injections[0].Before != 1 || before.Injections[0].Operation != "add" ||
		before.LastPrefix == nil || before.LastPrefix.MatchingTokens == 0 {
		t.Fatal("ACP inspection lost the active workspace rules, prompt anchors or prior request comparison")
	}
	if !slices.ContainsFunc(before.Tools, func(item wire.ContextTool) bool {
		return item.Name == "message_search" && json.Valid(item.InputSchema)
	}) {
		t.Fatal("context snapshot did not include the search tool schema")
	}

	extension("session/fold", req, nil)
	var after wire.ContextSnapshot
	extension("session/context", req, &after)
	if hasText(after, first) || !hasText(after, second) || !slices.ContainsFunc(after.History, func(item wire.ContextMessage) bool {
		return item.Kind == "handoff"
	}) {
		t.Fatalf("unexpected context after fold: %+v", after.History)
	}
	var retained wire.SearchPage
	extension("session/search", search, &retained)
	if len(retained.Matches) != 1 || retained.Matches[0] != match {
		t.Fatalf("fold changed the saved transcript: %+v", retained)
	}

	message := req
	message.Message.Anchor = match.Position()
	message.Message.Anchor.Offset = 0
	var original wire.MessagePage
	extension("session/message", message, &original)
	if original.Message.Text != first || original.Message.Coverage != "complete" || original.Next == nil {
		t.Fatalf("original message: %+v", original)
	}
	search.Search.Occurrences = true
	var all wire.SearchPage
	extension("session/search", search, &all)
	if len(all.Matches) != 2 || all.Matches[1].Sequence != original.Next.Sequence {
		t.Fatalf("occurrences: %+v, next: %+v", all, original.Next)
	}
	list, err := client.ListSessions(ctx, sdk.ListSessionsRequest{Cwd: &cwd})
	if err != nil || len(list.Sessions) != 1 {
		t.Fatalf("list: %+v, %v", list, err)
	}
	var pending wire.PendingSummary
	data, _ := json.Marshal(list.Sessions[0].Meta[wire.PendingCapability])
	if json.Unmarshal(data, &pending) != nil || pending.Plan || pending.Questions == nil || *pending.Questions != (wire.QuestionCounts{}) {
		t.Fatalf("pending summary: %s", data)
	}

	for _, mode := range []sdk.SessionConfigValueId{"persistent", "ultra"} {
		_, err := client.SetSessionConfigOption(ctx, sdk.SetSessionConfigOptionRequest{ValueId: &sdk.SetSessionConfigOptionValueId{
			SessionId: session.SessionId, ConfigId: "runtime_mode", Value: mode,
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	historyReq := wire.Request{SessionID: req.SessionID, Before: -1}
	var history wire.History
	extension("session/history", historyReq, &history)
	if len(history.ModelChanges) != 0 || len(updates.changes) != 0 {
		t.Fatal("unsent selection appeared in the transcript")
	}
	const next = "Continue after folding"
	prompt(next)
	extension("session/history", historyReq, &history)
	select {
	case value := <-updates.changes:
		raw, err := json.Marshal(value)
		var live wire.ModelChange
		if err != nil || json.Unmarshal(raw, &live) != nil || live.Previous.RuntimeMode != "" || live.Current.RuntimeMode != "ultra" ||
			live.AfterTurn != 2 || len(history.ModelChanges) != 1 || history.ModelChanges[0] != live || live.TurnID != history.Turns[2].ID {
			t.Fatalf("unexpected selection update: %s, history: %+v", raw, history.ModelChanges)
		}
	case <-ctx.Done():
		t.Fatal("missing selection update after sending")
	}
	var resumed wire.ContextSnapshot
	extension("session/context", req, &resumed)
	if !hasText(resumed, "Demo response: "+next) {
		t.Fatalf("same session did not record the next reply: %+v", resumed.History)
	}
	text := strings.Repeat("🙂测", 21)
	prompt(text)
	search.Search = wire.SearchQuery{Query: "测", Occurrences: true}
	var head, tail wire.SearchPage
	extension("session/search", search, &head)
	if len(head.Matches) != 20 || head.NextOccurrence == nil || head.Next != nil {
		t.Fatalf("first occurrence page: %+v", head)
	}
	search.Search.After = head.NextOccurrence
	extension("session/search", search, &tail)
	if len(tail.Matches) == 0 || tail.Matches[0].Role != "user" || tail.Matches[0].Sequence != head.Matches[0].Sequence || tail.Matches[0].Offset != 41 {
		t.Fatalf("second occurrence page: %+v", tail)
	}
	message.Message.Anchor = tail.Matches[0].Position()
	var last wire.MessagePage
	extension("session/message", message, &last)
	if last.Message.Text != "测" || last.Message.TotalChars != 42 || last.Message.Position != message.Message.Anchor {
		t.Fatalf("original at Unicode offset: %+v", last)
	}
	if _, err := client.CloseSession(ctx, sdk.CloseSessionRequest{SessionId: session.SessionId}); err != nil {
		t.Fatal(err)
	}
}
