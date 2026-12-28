package agent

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

	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/internal/blob"
	"clara/internal/testutil/toolfixture"
	"clara/internal/toolchannel"
	"clara/pkg/model"
)

func TestTickResidentKeepsInteractiveQueueAndContextSeparate(t *testing.T) {
	s, chat, at := testAgentTickOwner(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	before, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	claim := requireTickClaim(t, s, "tick-isolation", at+s.Limits().TickInterval.Milliseconds())
	entered, release := make(chan struct{}), make(chan struct{})
	const marker = "This is your heartbeat"
	const foreground = "queued while Tick runs"
	const legacy = "legacy input behind Tick"
	const automation = "automation event behind Tick"
	language := &capturedPromptModel{reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "create-memory", ToolCallName: "write",
					ToolCallInput: `{"path":"local:///mnt/tick-test.md","content":"---\ntype: memory\n---\n\nAn authorized memory."}`},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		close(entered)
		select {
		case <-release:
			return residentTextStream("private model output"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	s.Model = language
	type outcome struct {
		result tickResidentResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := s.runTickResident(ctx, claim.input)
		done <- outcome{result, err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Tick did not enter the model")
	}
	input := submitTest(t, s, chat.ID, foreground, "steer")
	if input.TurnID != "" || input.Status != "queued" {
		t.Fatalf("foreground input attached to Tick: %+v", input)
	}
	if turn, err := s.Send(ctx, "one", chat.ID, legacy, "", "legacy-tick-input", "user"); err != nil || turn != "" {
		t.Fatalf("legacy input did not wait for Tick: %q, %v", turn, err)
	}
	if turn, err := s.Clara.Enqueue(ctx, "one", chat.ID, "automation", automation, "during-tick"); err != nil || turn != "" {
		t.Fatalf("automation attached to Tick: %q, %v", turn, err)
	}
	if err := s.Clara.dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	countTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.RunIDEQ(claim.input.ID)))
	countTest(t, 0, s.DB.Event.Query().Where(event.TurnIDEQ(claim.input.ID)))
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
	for _, call := range language.calls {
		prompt := promptLayerText(call, model.MessageRoleUser)
		if !strings.Contains(prompt, marker) || strings.Contains(prompt, foreground) ||
			strings.Contains(prompt, legacy) || strings.Contains(prompt, automation) {
			t.Fatalf("Tick request mixed with the interactive queue: %s", prompt)
		}
	}
	body, err := s.Blobs.Scope(blob.Space).Read(ctx, "one", "/tick-test.md")
	if err != nil || !strings.Contains(string(body), "An authorized memory.") {
		t.Fatalf("expected normal memory tool to persist output: %q, %v", body, err)
	}
	if err := s.finishAgentTick(ctx, claim, completed.result, nil, now()); err != nil {
		t.Fatal(err)
	}
	finished, err := s.DB.Run.Get(ctx, claim.input.ID)
	if err != nil || finished.State != run.StateCompleted || len(finished.Checkpoint) != 0 {
		t.Fatalf("runtime kept temporary context: %+v, %v", finished, err)
	}
	after, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil || after.Version != before.Version || !bytes.Equal(after.History, before.History) ||
		!bytes.Equal(after.PromptWindow, before.PromptWindow) {
		t.Fatalf("Tick changed the interactive history: %+v, %v", after, err)
	}
	if err := s.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	turn := nextJob(t, s, chat.ID)
	if turn.turn == claim.input.ID {
		t.Fatal("the queue promoted the completed Tick")
	}
	if q := queueTest(t, s, chat.ID); len(q.Messages) != 2 || q.Messages[0].Text != foreground || q.Messages[1].Text != legacy {
		t.Fatalf("interactive queue was promoted prematurely: %+v", q)
	}
	state, err := s.begin(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := s.receive(ctx, turn, state)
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
	if q := queueTest(t, s, chat.ID); len(q.Messages) != 0 {
		t.Fatalf("queue after delivery: %+v", q)
	}
}

func TestTickResidentHeartbeatToolHints(t *testing.T) {
	const sourceURL = "https://example.com/heartbeat-release"
	const sourceText = "The latest release adds a workspace tool."
	for _, test := range []struct {
		name     string
		search   bool
		fetch    bool
		skip     bool
		disabled string
	}{
		{name: "messages disabled", disabled: "messages"},
		{name: "context disabled", disabled: "context"},
		{name: "scripts disabled", disabled: "codemode"},
		{name: "no web tools"},
		{name: "search only", search: true},
		{name: "search and fetch", search: true, fetch: true},
		{name: "web tools available and skipped", search: true, fetch: true, skip: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, _, _ := testAgentTickOwner(t)
			ctx := t.Context()
			if test.disabled != "" {
				if err := s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).
					SetComposer([]byte(`{"toolGroups":{"` + test.disabled + `":false}}`)).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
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
			if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: "Clara release"}); err != nil {
				t.Fatal(err)
			}
			language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if test.skip {
					return residentTextStream(""), nil
				}
				switch {
				case test.search && step == 1:
					return webFixtureCall("web_search", `{"query":"Clara release"}`), nil
				case test.fetch && step == 2:
					requirePromptText(t, memoryToolResult(t, call, "web_search"), sourceURL)
					return webFixtureCall("web_fetch", `{"url":"`+sourceURL+`"}`), nil
				case test.fetch && step == 3:
					requirePromptText(t, memoryToolResult(t, call, "web_fetch"), sourceText)
				case test.search && step == 2:
					requirePromptText(t, memoryToolResult(t, call, "web_search"), sourceURL)
				}
				return residentTextStream(""), nil
			}}
			s.Model = language
			claim := requireTickClaim(t, s, "heartbeat-tools", now())
			s.executeAgentTick(ctx, ctx, claim)
			var wantSearches, wantFetches int32
			if test.search && !test.skip {
				wantSearches = 1
			}
			if test.fetch && !test.skip {
				wantFetches = 1
			}
			if len(language.calls) != 1+int(wantSearches+wantFetches) || searches.Load() != wantSearches || fetches.Load() != wantFetches {
				t.Fatalf("unexpected calls in one heartbeat: %d model, %d search, %d fetch", len(language.calls), searches.Load(), fetches.Load())
			}
			call := language.calls[0]
			prompt := promptLayerText(call, model.MessageRoleUser)
			scripts := test.disabled != "codemode"
			messages := scripts && test.disabled != "messages"
			for name, want := range map[string]bool{
				"web_search": test.search, "web_fetch": test.fetch,
				"message_search": scripts && test.disabled != "context",
				"message_send":   messages, "manage_tick_subscriptions": messages, reportTickToolName: scripts,
			} {
				if gotTool, gotHint := promptTool(call, name), strings.Contains(prompt, name); gotTool != want || gotHint != want {
					t.Errorf("%s registered = %t, hint rendered = %t, want %t", name, gotTool, gotHint, want)
				}
			}
			if !strings.Contains(prompt, "Finish quietly") || strings.Contains(prompt, "Start with") {
				t.Fatalf("the heartbeat did not allow the Agent to choose its actions: %q", prompt)
			}
			status, err := s.ListAgentTicks(ctx, "one", 0)
			if err != nil || status.Running || len(status.Runs) != 1 || status.Runs[0].State != "discarded" {
				t.Fatalf("a silent heartbeat scheduled a separate check: %+v, %v", status, err)
			}
		})
	}
}

func TestTickResidentHeartbeatUsesNormalMessageSendAndReportsFollow(t *testing.T) {
	s, chat, _ := testAgentTickOwner(t)
	ctx := t.Context()
	const target = "Clara releases"
	const body = "An important new release is available."
	const summary = "Checked the release information."
	const binding = "heartbeat-telegram"
	if err := s.DB.ChannelBinding.Create().SetID(binding).SetAccountID("one").SetPlatform(channelbinding.PlatformTelegram).
		SetPeer("10").SetCredential([]byte{1}).SetCredentialHash("heartbeat-test").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	follow, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: target})
	if err != nil {
		t.Fatal(err)
	}
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil {
		t.Fatal(err)
	}
	claim := requireTickClaim(t, s, "heartbeat-send", status.NextAt)
	language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			prompt := promptLayerText(call, model.MessageRoleUser)
			if !strings.Contains(prompt, target) || !strings.Contains(prompt, follow.ID) {
				t.Error("new follow was not provided as a heartbeat clue")
			}
			return webFixtureCall("message_send", `{"channel":"web","text":"`+body+`"}`), nil
		case 2:
			input, _ := json.Marshal(SendOutput{Channel: modelChannelReference(binding), Text: body})
			return residentPartsStream(
				fixtureToolCall("telegram-message-fixture", "message_send", string(input)),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		case 3:
			input, _ := json.Marshal(map[string]any{"summary": summary, "checked_follow_ids": []string{follow.ID, follow.ID}})
			return webFixtureCall(reportTickToolName, string(input)), nil
		default:
			return residentTextStream(""), nil
		}
	}}
	s.Model = language
	s.executeAgentTick(ctx, ctx, claim)
	rows := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.TurnIDEQ(claim.input.ID), message.RoleEQ("assistant"))
	for channel, state := range map[string]string{"web": "delivered", binding: "pending"} {
		row, err := rows.Clone().Where(message.ChannelIDEQ(channel)).Only(ctx)
		if err != nil || row.Body != body || row.DeliveryState != state {
			t.Fatalf("heartbeat message to %s was not sent through personal Agent delivery: %+v, %v", channel, row, err)
		}
		if channel == binding {
			delivery, err := s.DB.ChannelDelivery.Get(ctx, row.Key)
			if err != nil || delivery.TurnID != claim.input.ID || delivery.BindingID != binding || delivery.State != "pending" {
				t.Fatalf("normal Telegram outbox did not retain the heartbeat message: %+v, %v", delivery, err)
			}
		}
	}
	status, err = s.ListAgentTicks(ctx, "one", 0)
	if err != nil || len(status.Runs) != 1 || status.Runs[0].State != "committed" ||
		status.Runs[0].OrganizationSummary != summary || status.Runs[0].Checked != 1 {
		t.Fatalf("heartbeat work was not recorded: %+v, %v", status, err)
	}
	follows, err := s.ListTickSubscriptions(ctx, "one")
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
		{name: "read shell", tool: "bash", input: `{"command":"cat /mnt/heartbeat.txt"}`, output: "original",
			state: "discarded", reason: "no_update", contents: "original"},
		{name: "temporary shell file", tool: "bash", input: `{"command":"printf scratch > /tmp/heartbeat.txt"}`, output: "Exit 0",
			state: "discarded", reason: "no_update", contents: "original"},
		{name: "unchanged durable file", tool: "bash", input: `{"command":"printf original > /mnt/heartbeat.txt"}`, output: "Exit 0",
			state: "discarded", reason: "no_update", contents: "original"},
		{name: "failed shell", tool: "bash", input: `{"command":"exit 1"}`, output: "Exit 1",
			state: "discarded", reason: "no_update", contents: "original"},
		{name: "brief expression", tool: faceExpressionToolName, input: `{"expression":"gentle"}`, output: `"emitted"`,
			state: "discarded", reason: "no_update", contents: "original"},
		{name: "durable shell write", tool: "bash", input: `{"command":"printf updated > /mnt/heartbeat.txt"}`, output: "Exit 0",
			state: "committed", reason: "organization_completed", contents: "updated"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, _, at := testAgentTickOwner(t)
			ctx := t.Context()
			writeTestMemory(t, s, memory)
			store := s.Blobs.Scope(blob.Space)
			if err := store.Write(ctx, "one", "/heartbeat.txt", []byte("original"), 0644, false, true); err != nil {
				t.Fatal(err)
			}
			s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					return webFixtureCall(test.tool, test.input), nil
				case 2:
					if test.name == "failed shell" {
						value, ok := questionTestResults(call)[test.tool+"-fixture"].(model.ToolResultOutputContentError)
						if !ok || !strings.Contains(value.Error.Error(), test.output) {
							t.Errorf("failed shell result %+v", value)
						}
					} else {
						requirePromptText(t, memoryToolResult(t, call, test.tool), test.output)
					}
					return webFixtureCall(reportTickToolName, `{"summary":"`+summary+`"}`), nil
				default:
					return residentTextStream(""), nil
				}
			}}
			claim := requireTickClaim(t, s, "heartbeat-activity", at+s.Limits().TickInterval.Milliseconds())
			s.executeAgentTick(ctx, ctx, claim)
			status, err := s.ListAgentTicks(ctx, "one", 0)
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
	s, chat, at := testAgentTickOwner(t)
	ctx := t.Context()
	const previous = "Prefer plain text."
	const updated = "Prefer Markdown."
	writeTestMemory(t, s, previous+"\n")
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			requireMemoryImmediatelyBefore(t, call, previous, "This is your heartbeat")
			return webFixtureCall("read", `{"path":"local:///MEMORY.md"}`), nil
		case 2:
			result := memoryToolResult(t, call, "read")
			requirePromptText(t, result, previous)
			input := promptJSON(map[string]any{"path": "local:///MEMORY.md", "edits": []map[string]string{{"oldText": previous, "newText": updated}}})
			return webFixtureCall("edit", input), nil
		default:
			return residentTextStream(""), nil
		}
	}}
	claim := requireTickClaim(t, s, "update-account-memory", at+s.Limits().TickInterval.Milliseconds())
	s.executeAgentTick(ctx, ctx, claim)
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || len(status.Runs) != 1 || status.Runs[0].State != "committed" {
		t.Fatalf("account memory update was not committed: %+v, %v", status, err)
	}
	body, err := s.Blobs.Scope(blob.Memory).Read(ctx, "one", blob.MemoryPath)
	if err != nil || string(body) != updated+"\n" {
		t.Fatalf("account memory = %q, %v", body, err)
	}

	language := &capturedPromptModel{reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
		return residentTextStream(""), nil
	}}
	s.Model = language
	claim = requireTickClaim(t, s, "load-account-memory", status.NextAt)
	s.executeAgentTick(ctx, ctx, claim)
	if len(language.calls) != 1 {
		t.Fatalf("expected one model call during the next heartbeat, got %d", len(language.calls))
	}
	requireMemoryImmediatelyBefore(t, language.calls[0], updated, "This is your heartbeat")

	const input = "How should replies be formatted?"
	submitTest(t, s, chat.ID, input, "steer")
	foreground := nextJob(t, s, chat.ID)
	if err := s.execute(ctx, foreground, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 2 {
		t.Fatalf("expected one more model call during the foreground chat, got %d total", len(language.calls))
	}
	requireMemoryImmediatelyBefore(t, language.calls[1], updated, input)
}

func TestReportTickRecordsSummaryFollowAndSchedule(t *testing.T) {
	var report tickOrganizationReport
	tool := reportTickTool(&report, 2*time.Hour)
	legacy, err := tool.Run(t.Context(), model.ToolCall{Input: `{"memory":"Routine checks: no changes."}`})
	if err != nil || !legacy.IsError {
		t.Fatalf("report_tick accepted a legacy memory argument: %+v, %v", legacy, err)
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
	s, chat, at := testAgentTickOwner(t)
	ctx := t.Context()
	claim := requireTickClaim(t, s, "heartbeat-send-before-failure", at+s.Limits().TickInterval.Milliseconds())
	s.Model = &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return webFixtureCall("message_send", `{"channel":"web","text":"An important update."}`), nil
		}
		return nil, errors.New("fixture model failed after sending")
	}}
	s.executeAgentTick(ctx, ctx, claim)
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || len(status.Runs) != 1 || status.Runs[0].State != "failed" {
		t.Fatalf("failed Tick did not report a failure: %+v, %v", status, err)
	}
	row, err := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.TurnIDEQ(claim.input.ID), message.RoleEQ("assistant")).Only(ctx)
	if err != nil || row.Body != "An important update." || row.DeliveryState != "delivered" {
		t.Fatalf("accepted send disappeared after error: %+v, %v", row, err)
	}
}

func TestTickResidentPauseCancelsAndSettlesBackgroundRun(t *testing.T) {
	s, chat, _ := testAgentTickOwner(t)
	ctx := t.Context()
	if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: "Clara releases"}); err != nil {
		t.Fatal(err)
	}
	scheduled, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	s.Model = &capturedPromptModel{reply: func(ctx context.Context, _ model.Call, _ int) (model.StreamResponse, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	j := job{turn: "tick-pause", account: "one", conversation: chat.ID}
	active, cancel, acquired := s.acquire(ctx, j)
	if !acquired {
		t.Fatal("could not reserve Tick")
	}
	defer s.release(j, cancel)
	claim := requireTickClaim(t, s, j.turn, scheduled.NextAt)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.executeAgentTick(ctx, active, claim)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Tick did not enter the model")
	}
	paused, err := s.ControlClara(ctx, "one", chat.ID, "pause")
	if err != nil || !paused.Paused || paused.QueuePaused {
		t.Fatalf("pausing Tick changed the conversational queue: %+v, %v", paused, err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("paused Tick was not settled")
	}
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || !status.Paused || status.Running || len(status.Runs) != 1 || status.Runs[0].Reason != "paused" ||
		status.NextAt != status.Runs[0].FinishedAt {
		t.Fatalf("unsuccessful Tick pause: %+v, %v", status, err)
	}
	row, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil || row.State != run.StateInterrupted || !row.Acknowledged {
		t.Fatalf("paused Tick still blocks foreground execution: %+v, %v", row, err)
	}
}
