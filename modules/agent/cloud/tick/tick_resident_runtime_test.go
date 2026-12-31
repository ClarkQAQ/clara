package tick_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/selected/channels/cloud/tools"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/subscriptions"
	turnstate "clara/internal/selected/chat/cloud/turn"
	ticktools "clara/internal/selected/personal-agent/agent"
	"clara/internal/selected/storage/cloud"
	"clara/internal/testutil/toolfixture"
	"clara/pkg/model"
)

func TestTickResidentKeepsInteractiveQueueAndContextSeparate(t *testing.T) {
	s, chat, at := agenttest.TestAgentTickOwner(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	before, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	claim := agenttest.RequireTickClaim(t, s, "tick-isolation", at+s.Limits().TickInterval.Milliseconds())
	entered, release := make(chan struct{}), make(chan struct{})
	const marker = "This is your heartbeat"
	const foreground = "queued while Tick runs"
	const legacy = "legacy input behind Tick"
	const automation = "automation event behind Tick"
	language := &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return agenttest.ResidentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "create-memory", ToolCallName: "write",
					ToolCallInput: `{"path":"local:///mnt/tick-test.md","content":"---\ntype: memory\n---\n\nAn authorized memory."}`},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		close(entered)
		select {
		case <-release:
			return agenttest.ResidentTextStream("private model output"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	s.Model = language
	type outcome struct {
		result turnstate.TickResidentResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := s.Ticks.RunTickResident(ctx, claim.Input)
		done <- outcome{result, err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Tick did not enter the model")
	}
	input := agenttest.SubmitTest(t, s, chat.ID, foreground, "steer")
	if input.TurnID != "" || input.Status != "queued" {
		t.Fatalf("foreground input attached to Tick: %+v", input)
	}
	if turn, err := s.Conversations.Send(ctx, "one", chat.ID, legacy, "", "legacy-tick-input", "user"); err != nil || turn != "" {
		t.Fatalf("legacy input did not wait for Tick: %q, %v", turn, err)
	}
	if turn, err := s.Conversations.Enqueue(ctx, "one", chat.ID, "automation", automation, "during-tick"); err != nil || turn != "" {
		t.Fatalf("automation attached to Tick: %q, %v", turn, err)
	}
	if err := s.Workers.DispatchResident(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.RunIDEQ(claim.Input.ID)))
	agenttest.CountTest(t, 0, s.DB.Event.Query().Where(event.TurnIDEQ(claim.Input.ID)))
	close(release)
	var completed outcome
	select {
	case completed = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Tick did not finish")
	}
	if completed.err != nil || !completed.result.Acted {
		t.Fatalf("Tick could not use the Agent's memory tool: %+v", completed)
	}
	for _, call := range language.Calls {
		prompt := agenttest.PromptLayerText(call, model.MessageRoleUser)
		if !strings.Contains(prompt, marker) || strings.Contains(prompt, foreground) ||
			strings.Contains(prompt, legacy) || strings.Contains(prompt, automation) {
			t.Fatalf("Tick request mixed with the interactive queue: %s", prompt)
		}
	}
	body, err := s.Blobs.Scope(blob.Space).Read(ctx, "one", "/tick-test.md")
	if err != nil || !strings.Contains(string(body), "An authorized memory.") {
		t.Fatalf("expected normal memory tool to persist output: %q, %v", body, err)
	}
	if err := s.Ticks.FinishAgentTick(ctx, claim, completed.result, nil, host.Now()); err != nil {
		t.Fatal(err)
	}
	finished, err := s.DB.Run.Get(ctx, claim.Input.ID)
	if err != nil || finished.State != run.StateCompleted || len(finished.Checkpoint) != 0 {
		t.Fatalf("runtime kept temporary context: %+v, %v", finished, err)
	}
	after, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
	if err != nil || after.Version != before.Version || !bytes.Equal(after.History, before.History) ||
		!bytes.Equal(after.PromptWindow, before.PromptWindow) {
		t.Fatalf("Tick changed the interactive history: %+v, %v", after, err)
	}
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	turn := agenttest.NextJob(t, s, chat.ID)
	if turn.Turn == claim.Input.ID {
		t.Fatal("the queue promoted the completed Tick")
	}
	if q := agenttest.QueueTest(t, s, chat.ID); len(q.Messages) != 2 || q.Messages[0].Text != foreground || q.Messages[1].Text != legacy {
		t.Fatalf("interactive queue was promoted prematurely: %+v", q)
	}
	state, err := s.Execution.Begin(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := s.Execution.Receive(ctx, turn, state)
	if err != nil || len(inputs) != 3 {
		t.Fatalf("interactive inputs: %d %v", len(inputs), err)
	}
	for _, text := range []string{foreground, legacy, automation} {
		found := false
		for _, input := range inputs {
			part, ok := model.AsMessagePart[model.TextPart](input.Content[0])
			if ok && strings.Contains(part.Text, text) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing input %q", text)
		}
	}
	if q := agenttest.QueueTest(t, s, chat.ID); len(q.Messages) != 0 {
		t.Fatalf("queue after delivery: %+v", q)
	}
}

func TestTickResidentHeartbeatToolHints(t *testing.T) {
	const sourceURL = "https://example.com/heartbeat-release"
	const sourceText = "The latest release adds a workspace tool."
	for _, test := range []struct {
		name   string
		search bool
		fetch  bool
		skip   bool
	}{
		{name: "no web tools"},
		{name: "search only", search: true},
		{name: "search and fetch", search: true, fetch: true},
		{name: "web tools available and skipped", search: true, fetch: true, skip: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, _, _ := agenttest.TestAgentTickOwner(t)
			ctx := t.Context()
			var searches, fetches atomic.Int32
			if test.search {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/mega/search":
						searches.Add(1)
						_, _ = w.Write([]byte(`{"results":[{"type":"organic","title":"Release notes","url":"` + sourceURL + `","snippet":"Search result"}]}`))
					case "/extract":
						fetches.Add(1)
						_ = json.NewEncoder(w).Encode(map[string]string{"title": "Release notes", "markdown": sourceText})
					default:
						t.Errorf("unexpected heartbeat web request: %s", r.URL.Path)
						http.NotFound(w, r)
					}
				}))
				defer upstream.Close()
				s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: "openserp", Endpoint: upstream.URL, FetchEnabled: test.fetch})
			}
			if _, err := s.Subscriptions.PutSubscription(ctx, "one", subscriptions.TickSubscription{Target: "Clara release"}); err != nil {
				t.Fatal(err)
			}
			language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if test.skip {
					return agenttest.ResidentTextStream(""), nil
				}
				switch {
				case test.search && step == 1:
					return agenttest.WebFixtureCall("clara__web__search", `{"query":"Clara release"}`), nil
				case test.fetch && step == 2:
					agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "clara__web__search"), sourceURL)
					return agenttest.WebFixtureCall("clara__web__fetch", `{"url":"`+sourceURL+`"}`), nil
				case test.fetch && step == 3:
					agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "clara__web__fetch"), sourceText)
				case test.search && step == 2:
					agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "clara__web__search"), sourceURL)
				}
				return agenttest.ResidentTextStream(""), nil
			}}
			s.Model = language
			claim := agenttest.RequireTickClaim(t, s, "heartbeat-tools", host.Now())
			s.Ticks.ExecuteAgentTick(ctx, ctx, claim)
			var wantSearches, wantFetches int32
			if test.search && !test.skip {
				wantSearches = 1
			}
			if test.fetch && !test.skip {
				wantFetches = 1
			}
			if len(language.Calls) != 1+int(wantSearches+wantFetches) || searches.Load() != wantSearches || fetches.Load() != wantFetches {
				t.Fatalf("unexpected calls in one heartbeat: %d model, %d search, %d fetch", len(language.Calls), searches.Load(), fetches.Load())
			}
			call := language.Calls[0]
			prompt := agenttest.PromptLayerText(call, model.MessageRoleUser)
			for name, want := range map[string]bool{
				"clara__web__search": test.search, "clara__web__fetch": test.fetch,
				"clara__context__list": true, "clara__message__send": true, "clara__tick__manage_subscriptions": true, ticktools.ReportTickToolName: true,
			} {
				if gotTool, gotHint := agenttest.PromptTool(call, name), strings.Contains(prompt, name); gotTool != want || gotHint != want {
					t.Errorf("%s registered = %t, hint rendered = %t, want %t", name, gotTool, gotHint, want)
				}
			}
			if !strings.Contains(prompt, "Finish quietly") || strings.Contains(prompt, "Start with") {
				t.Fatalf("the heartbeat did not allow the Agent to choose its actions: %q", prompt)
			}
			status, err := s.Subscriptions.List(ctx, "one", 0)
			if err != nil || status.Running || len(status.Runs) != 1 || status.Runs[0].State != "discarded" {
				t.Fatalf("a silent heartbeat scheduled a separate check: %+v, %v", status, err)
			}
		})
	}
}

func TestTickResidentHeartbeatUsesNormalMessageSendAndReportsFollow(t *testing.T) {
	s, chat, _ := agenttest.TestAgentTickOwner(t)
	ctx := t.Context()
	const target = "Clara releases"
	const body = "An important new release is available."
	const summary = "Checked the release information."
	const binding = "heartbeat-telegram"
	if err := s.DB.ChannelBinding.Create().SetID(binding).SetAccountID("one").SetPlatform(channelbinding.PlatformTelegram).
		SetPeer("10").SetCredential([]byte{1}).SetCredentialHash("heartbeat-test").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	follow, err := s.Subscriptions.PutSubscription(ctx, "one", subscriptions.TickSubscription{Target: target})
	if err != nil {
		t.Fatal(err)
	}
	status, err := s.Subscriptions.List(ctx, "one", 0)
	if err != nil {
		t.Fatal(err)
	}
	claim := agenttest.RequireTickClaim(t, s, "heartbeat-send", status.NextAt)
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			prompt := agenttest.PromptLayerText(call, model.MessageRoleUser)
			if !strings.Contains(prompt, target) || !strings.Contains(prompt, follow.ID) {
				t.Error("new follow was not provided as a heartbeat clue")
			}
			return agenttest.WebFixtureCall("clara__message__send", `{"channel":"web","text":"`+body+`"}`), nil
		case 2:
			input, _ := json.Marshal(chatlog.SendOutput{Channel: chatlog.ModelChannelReference(binding), Text: body})
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("telegram-message-fixture", "clara__message__send", string(input)),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		case 3:
			input, _ := json.Marshal(map[string]any{"summary": summary, "checked_follow_ids": []string{follow.ID, follow.ID}})
			return agenttest.WebFixtureCall(ticktools.ReportTickToolName, string(input)), nil
		default:
			return agenttest.ResidentTextStream(""), nil
		}
	}}
	s.Model = language
	s.Ticks.ExecuteAgentTick(ctx, ctx, claim)
	rows := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.TurnIDEQ(claim.Input.ID), message.RoleEQ("assistant"))
	for channel, state := range map[string]string{"web": "delivered", binding: "pending"} {
		row, err := rows.Clone().Where(message.ChannelIDEQ(channel)).Only(ctx)
		if err != nil || row.Body != body || row.DeliveryState != state {
			t.Fatalf("heartbeat message to %s was not sent through personal Agent delivery: %+v, %v", channel, row, err)
		}
		if channel == binding {
			delivery, err := s.DB.ChannelDelivery.Get(ctx, row.Key)
			if err != nil || delivery.TurnID != claim.Input.ID || delivery.BindingID != binding || delivery.State != "pending" {
				t.Fatalf("normal Telegram outbox did not retain the heartbeat message: %+v, %v", delivery, err)
			}
		}
	}
	status, err = s.Subscriptions.List(ctx, "one", 0)
	if err != nil || len(status.Runs) != 1 || status.Runs[0].State != "committed" ||
		status.Runs[0].OrganizationSummary != summary || status.Runs[0].Checked != 1 {
		t.Fatalf("heartbeat work was not recorded: %+v, %v", status, err)
	}
	follows, err := s.Subscriptions.ListSubscriptions(ctx, "one")
	if err != nil || len(follows) != 1 || follows[0].LastCheckedAt != status.Runs[0].FinishedAt {
		t.Fatalf("heartbeat did not record the follow check: %+v, %v", follows, err)
	}
}

func TestTickResidentUsesCommittedChangesForRunStatus(t *testing.T) {
	const memory = "Prefer brief replies."
	const summary = "Routine check complete. No new feedback or requests."
	for _, test := range []struct {
		name, tool, input, output, state, reason, contents string
	}{
		{name: "read file", tool: "read", input: `{"path":"/mnt/heartbeat.txt"}`, output: "original", state: "discarded", reason: "no_update", contents: "original"},
		{name: "unchanged durable file", tool: "write", input: `{"path":"/mnt/heartbeat.txt","content":"original"}`, output: "Successfully wrote", state: "discarded", reason: "no_update", contents: "original"},
		{name: "failed read", tool: "read", input: `{"path":"/mnt/missing.txt"}`, output: "not_found", state: "discarded", reason: "no_update", contents: "original"},
		{name: "brief expression", tool: msgcontract.FaceExpressionToolName, input: `{"expression":"gentle"}`, output: `"emitted"`,
			state: "discarded", reason: "no_update", contents: "original"},
		{name: "durable file write", tool: "write", input: `{"path":"/mnt/heartbeat.txt","content":"updated"}`, output: "Successfully wrote",
			state: "committed", reason: "organization_completed", contents: "updated"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, _, at := agenttest.TestAgentTickOwner(t)
			ctx := t.Context()
			agenttest.WriteTestMemory(t, s, memory)
			store := s.Blobs.Scope(blob.Space)
			if err := store.Write(ctx, "one", "/heartbeat.txt", []byte("original"), 0644, false, true); err != nil {
				t.Fatal(err)
			}
			s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					return agenttest.WebFixtureCall(test.tool, test.input), nil
				case 2:
					if test.name == "failed read" {
						value, ok := agenttest.QuestionTestResults(call)[test.tool+"-fixture"].(model.ToolResultOutputContentError)
						if !ok || !strings.Contains(value.Error.Error(), test.output) {
							t.Errorf("failed read result %+v", value)
						}
					} else {
						agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, test.tool), test.output)
					}
					return agenttest.WebFixtureCall(ticktools.ReportTickToolName, `{"summary":"`+summary+`"}`), nil
				default:
					return agenttest.ResidentTextStream(""), nil
				}
			}}
			claim := agenttest.RequireTickClaim(t, s, "heartbeat-activity", at+s.Limits().TickInterval.Milliseconds())
			s.Ticks.ExecuteAgentTick(ctx, ctx, claim)
			status, err := s.Subscriptions.List(ctx, "one", 0)
			if err != nil || len(status.Runs) != 1 {
				t.Fatalf("expected one heartbeat run: %+v, %v", status, err)
			}
			result := status.Runs[0]
			if result.State != test.state || result.Reason != test.reason || result.OrganizationSummary != summary {
				t.Fatalf("unexpected heartbeat outcome: %+v", result)
			}
			read, err := store.Read(ctx, "one", "/heartbeat.txt")
			if err != nil || string(read) != test.contents {
				t.Fatalf("stored contents = %q, %v", read, err)
			}
			read, err = s.Blobs.Scope(blob.Memory).Read(ctx, "one", blob.MemoryPath)
			if err != nil || string(read) != memory {
				t.Fatalf("routine report changed account memory: %q, %v", read, err)
			}
		})
	}
}

func TestTickResidentUpdatesAccountMemory(t *testing.T) {
	s, chat, at := agenttest.TestAgentTickOwner(t)
	ctx := t.Context()
	const previous = "Prefer plain text."
	const updated = "Prefer Markdown."
	agenttest.WriteTestMemory(t, s, previous+"\n")
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			agenttest.RequireMemoryImmediatelyBefore(t, call, previous, "This is your heartbeat")
			return agenttest.WebFixtureCall("read", `{"path":"local:///MEMORY.md"}`), nil
		case 2:
			result := agenttest.MemoryToolResult(t, call, "read")
			agenttest.RequirePromptText(t, result, previous)
			input := host.PromptJSON(map[string]any{"path": "local:///MEMORY.md", "edits": []map[string]string{{"oldText": previous, "newText": updated}}})
			return agenttest.WebFixtureCall("edit", input), nil
		default:
			return agenttest.ResidentTextStream(""), nil
		}
	}}
	claim := agenttest.RequireTickClaim(t, s, "update-account-memory", at+s.Limits().TickInterval.Milliseconds())
	s.Ticks.ExecuteAgentTick(ctx, ctx, claim)
	status, err := s.Subscriptions.List(ctx, "one", 0)
	if err != nil || len(status.Runs) != 1 || status.Runs[0].State != "committed" {
		t.Fatalf("account memory update was not committed: %+v, %v", status, err)
	}
	body, err := s.Blobs.Scope(blob.Memory).Read(ctx, "one", blob.MemoryPath)
	if err != nil || string(body) != updated+"\n" {
		t.Fatalf("account memory = %q, %v", body, err)
	}

	language := &agenttest.CapturedPromptModel{Reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
		return agenttest.ResidentTextStream(""), nil
	}}
	s.Model = language
	claim = agenttest.RequireTickClaim(t, s, "load-account-memory", status.NextAt)
	s.Ticks.ExecuteAgentTick(ctx, ctx, claim)
	if len(language.Calls) != 1 {
		t.Fatalf("expected one model call during the next heartbeat, got %d", len(language.Calls))
	}
	agenttest.RequireMemoryImmediatelyBefore(t, language.Calls[0], updated, "This is your heartbeat")

	const input = "How should replies be formatted?"
	agenttest.SubmitTest(t, s, chat.ID, input, "steer")
	foreground := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Execute(ctx, foreground, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 2 {
		t.Fatalf("expected one more model call during the foreground chat, got %d total", len(language.Calls))
	}
	agenttest.RequireMemoryImmediatelyBefore(t, language.Calls[1], updated, input)
}

func TestReportTickRecordsSummaryFollowAndSchedule(t *testing.T) {
	var report turnstate.TickOrganizationReport
	tool := ticktools.ReportTickTool(&report, 2*time.Hour)
	legacy, err := tool.Run(t.Context(), model.ToolCall{Input: `{"memory":"Routine checks: no changes."}`})
	if err != nil || !legacy.IsError {
		t.Fatalf("clara__tick__report accepted a legacy memory argument: %+v, %v", legacy, err)
	}
	invalid, err := tool.Run(t.Context(), model.ToolCall{Input: `{"only_if_new_messages":true}`})
	if err != nil || !invalid.IsError || report.OnlyIfNewMessages {
		t.Fatalf("conditional check without delay %+v, %v", invalid, err)
	}
	early, err := tool.Run(t.Context(), model.ToolCall{Input: `{"next_after_seconds":30,"only_if_new_messages":true}`})
	if err != nil || early.IsError || !report.OnlyIfNewMessages {
		t.Fatalf("missing conditional check %+v, %v", early, err)
	}
	result, err := tool.Run(t.Context(), model.ToolCall{Input: `{"summary":"Routine checks: no changes.","next_after_seconds":90,"checked_follow_ids":["follow-1"]}`})
	if err != nil || result.IsError || report.Summary != "Routine checks: no changes." ||
		report.OnlyIfNewMessages || report.NextAfter != 90*time.Second || len(report.CheckedFollowIDs) != 1 || report.CheckedFollowIDs[0] != "follow-1" {
		t.Fatalf("unexpected heartbeat report: %+v, %v", report, err)
	}
}

func TestTickResidentKeepsAcceptedSendWhenLoopFails(t *testing.T) {
	s, chat, at := agenttest.TestAgentTickOwner(t)
	ctx := t.Context()
	claim := agenttest.RequireTickClaim(t, s, "heartbeat-send-before-failure", at+s.Limits().TickInterval.Milliseconds())
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return agenttest.WebFixtureCall("clara__message__send", `{"channel":"web","text":"An important update."}`), nil
		}
		return nil, errors.New("fixture model failed after sending")
	}}
	s.Ticks.ExecuteAgentTick(ctx, ctx, claim)
	status, err := s.Subscriptions.List(ctx, "one", 0)
	if err != nil || len(status.Runs) != 1 || status.Runs[0].State != "failed" {
		t.Fatalf("failed Tick did not report a failure: %+v, %v", status, err)
	}
	row, err := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.TurnIDEQ(claim.Input.ID), message.RoleEQ("assistant")).Only(ctx)
	if err != nil || row.Body != "An important update." || row.DeliveryState != "delivered" {
		t.Fatalf("accepted send disappeared after error: %+v, %v", row, err)
	}
}

func TestTickResidentPauseCancelsAndSettlesBackgroundRun(t *testing.T) {
	s, chat, _ := agenttest.TestAgentTickOwner(t)
	ctx := t.Context()
	if _, err := s.Subscriptions.PutSubscription(ctx, "one", subscriptions.TickSubscription{Target: "Clara releases"}); err != nil {
		t.Fatal(err)
	}
	scheduled, err := s.Subscriptions.List(ctx, "one", 0)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	s.Model = &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, _ model.Call, _ int) (model.StreamResponse, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	j := turnstate.Job{Identity: turnstate.Identity{Turn: "tick-pause", Account: "one", Conversation: chat.ID}}
	active, cancel, acquired := s.Scheduler.Acquire(ctx, j.Identity)
	if !acquired {
		t.Fatal("could not reserve Tick")
	}
	defer s.Scheduler.Release(j.Identity, cancel)
	claim := agenttest.RequireTickClaim(t, s, j.Turn, scheduled.NextAt)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Ticks.ExecuteAgentTick(ctx, active, claim)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Tick did not enter the model")
	}
	paused, err := s.Conversations.ControlClara(ctx, "one", chat.ID, "pause")
	if err != nil || !paused.Paused || paused.QueuePaused {
		t.Fatalf("pausing Tick changed the conversational queue: %+v, %v", paused, err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("paused Tick was not settled")
	}
	status, err := s.Subscriptions.List(ctx, "one", 0)
	if err != nil || !status.Paused || status.Running || len(status.Runs) != 1 || status.Runs[0].Reason != "paused" ||
		status.NextAt != status.Runs[0].FinishedAt {
		t.Fatalf("unsuccessful Tick pause: %+v, %v", status, err)
	}
	row, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || row.State != run.StateInterrupted || !row.Acknowledged {
		t.Fatalf("paused Tick still blocks foreground execution: %+v, %v", row, err)
	}
}
