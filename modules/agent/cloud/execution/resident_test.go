package execution_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/apperror"
	contexttools "clara/internal/selected/agent/agent/context"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/channels/agent"
	"clara/internal/selected/channels/cloud/wire"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestIndependentResidentRuntimeAndSilentCompletion(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Enqueue(ctx, "one", c.ID, "tick", "internal check", "silent-test"); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, c.ID)
	agenttest.CountTest(t, 0, s.DB.Client.Run.Query().Where(run.IDEQ(j.Turn), run.KindEQ(run.KindOrdinary)))
	s.Model = quietModel{}
	if err := s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	messages := agenttest.Transcript(t, s, c.ID)
	if len(messages) != 0 {
		t.Fatalf("internal prose became a message: %v", messages)
	}
	finished, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || finished.State != run.StateCompleted || finished.Kind != run.KindClara {
		t.Fatalf("resident run did not complete: %v %v", finished, err)
	}
}

type quietModel struct{ demo.Fixture }

func TestResidentReadReceiptRequiresCommittedInput(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprintf("conflict=%v", conflict), func(t *testing.T) {
			s := agenttest.New(t)
			ctx := context.Background()
			c, err := s.Conversations.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			input := agenttest.SubmitTest(t, s, c.ID, "read me", "steer")
			j := agenttest.NextJob(t, s, c.ID)
			state, err := s.Execution.Begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			check := func(want string) {
				t.Helper()
				saved, err := chatlog.ReplyMessage(ctx, s.DB.Client, c.ID, input.MessageID)
				if err != nil || saved.DeliveryState != want {
					t.Fatalf("delivery state = %v, want %q: %v", saved, want, err)
				}
			}
			check("")
			notification := s.DB.Event.Query().Where(event.KindEQ("message"), event.BodyEQ(input.MessageID))
			agenttest.CountTest(t, 0, notification.Clone())
			if conflict {
				state.ContextVersion--
			}
			_, err = s.Execution.Receive(ctx, j, state)
			if conflict {
				if !errors.Is(err, host.ErrBusy) {
					t.Fatalf("expected context conflict: %v", err)
				}
				check("")
				agenttest.CountTest(t, 0, notification.Clone())
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			check("read")
			agenttest.CountTest(t, 1, notification.Clone())
		})
	}
}

func TestResidentPromptWindowSurvivesRecoveryAndPause(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	resident, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	submission := agenttest.SubmitTest(t, s, resident.ID, "retained message", "steer")
	j := agenttest.NextJob(t, s, resident.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	_, window, err := (prompt.Window{}).Prepare(state.History, nil)
	if err != nil {
		t.Fatal(err)
	}
	state.PromptWindow, err = window.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	resumed, err := s.Execution.Begin(ctx, j)
	if err != nil || !bytes.Equal(resumed.PromptWindow, state.PromptWindow) || !window.Matches(resumed.History) {
		t.Fatalf("recovery lost the matching window: %v", err)
	}
	if _, err := s.Conversations.ControlClara(ctx, "one", resident.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	paused, err := chatlog.WorkingContext(ctx, s.DB.Client, resident.ID)
	if err != nil || !bytes.Equal(paused.PromptWindow, state.PromptWindow) {
		t.Fatalf("pause changed the prompt window: %v", err)
	}
	if _, err := s.Conversations.ControlClara(ctx, "one", resident.ID, "reset"); err != nil {
		t.Fatal(err)
	}
	reset, err := chatlog.WorkingContext(ctx, s.DB.Client, resident.ID)
	if err != nil || len(reset.PromptWindow) != 0 || string(reset.History) != "[]" {
		t.Fatalf("reset kept prompt state: %+v %v", reset, err)
	}
	page, err := s.Search.Recall(ctx, "one", resident.ID, chatsearch.MessageSearch{Message: submission.MessageID})
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Text != "retained message" {
		t.Fatalf("reset removed permanent input: %+v %v", page, err)
	}
}

func (quietModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	return agenttest.ResidentTextStream("internal reasoning prose"), nil
}

type residentReplyModel struct {
	demo.Fixture
	t            *testing.T
	script       []string
	calls        int
	wantReminder bool
}

func (m *residentReplyModel) Stream(_ context.Context, call model.Call) (model.StreamResponse, error) {
	m.t.Helper()
	if m.calls >= len(m.script) {
		m.t.Fatal("unbounded reply correction")
	}
	raw, _ := json.Marshal(call.Prompt)
	reminder := strings.Contains(string(raw), "Runtime delivery reminder:")
	if reminder != m.wantReminder {
		m.t.Fatalf("reminder=%v, want %v", reminder, m.wantReminder)
	}
	agenttest.RequirePromptText(m.t, agenttest.PromptLayerText(call, model.MessageRoleDeveloper),
		"Only messages sent with clara__message__send reach the user", "return await tools.clara__message__send({channel, text})")
	found := false
	for _, info := range agenttest.AvailableTools(call) {
		if info.GetName() == "finish_silently" {
			m.t.Fatal("retired finish tool was exposed to the model")
		}
		found = found || info.GetName() == "clara__message__send"
	}
	if !found {
		m.t.Fatal("clara__message__send not exposed to model")
	}
	step := m.script[m.calls]
	m.calls++
	switch step {
	case "prose":
		m.wantReminder = true
		return agenttest.ResidentTextStream("private answer that was never sent"), nil
	case "silent":
		return agenttest.ResidentTextStream(""), nil
	case "react":
		for _, item := range call.Prompt {
			header, _, ok := chatlog.ModelInputHeader(item)
			if !ok || header.Event != "user" || header.ID == "" {
				continue
			}
			emoji := "👍"
			input, err := json.Marshal(messaging.MessageReactionInput{MessageID: header.ID, Emoji: &emoji})
			if err != nil {
				return nil, err
			}
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("react", messaging.MessageReactionTool, string(input)),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		return nil, errors.New("model did not receive the message to react to")
	default:
		input, _ := json.Marshal(chatlog.SendOutput{Channel: step, Text: fmt.Sprintf("visible answer %d", m.calls)})
		return agenttest.ResidentPartsStream(
			agenttest.FixtureToolCall(fmt.Sprintf("send-%d", m.calls), "clara__message__send", string(input)),
			model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
		), nil
	}
}

func TestResidentReplyCorrection(t *testing.T) {
	for _, test := range []struct {
		name     string
		script   []string
		status   string
		messages int
		plan     bool
	}{
		{"corrected", []string{"prose", "web", "silent"}, "completed", 2, false},
		{"refused", []string{"prose", "prose"}, "failed", 1, false},
		{"intentional silence", []string{"silent"}, "completed", 1, false},
		{"clarified silence", []string{"prose", "silent"}, "completed", 1, false},
		{"already sent", []string{"web", "silent"}, "completed", 2, false},
		{"multiple sends", []string{"web", "web", "silent"}, "completed", 3, false},
		{"reaction only", []string{"react", "silent"}, "completed", 1, false},
		{"failed send corrected", []string{"missing-channel", "prose", "web", "silent"}, "completed", 2, false},
		{"plan mode", []string{"prose", "web", "silent"}, "completed", 2, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := context.Background()
			c, err := s.Conversations.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			incoming := agenttest.SubmitTest(t, s, c.ID, "hello", "steer")
			j := agenttest.NextJob(t, s, c.ID)
			j.Plan = test.plan
			language := &residentReplyModel{t: t, script: test.script}
			s.Model = language
			if err := s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
				t.Fatal(err)
			}
			current, err := s.DB.Run.Get(ctx, j.Turn)
			if err != nil {
				t.Fatal(err)
			}
			status := string(current.State)
			message, detail := apperror.Decode(current.Error)
			if status != test.status || language.calls != len(test.script) {
				t.Fatalf("status=%s calls=%d", status, language.calls)
			}
			var wantMessage, wantReason string
			if test.status == "failed" {
				wantMessage = chats.ErrMessageNotSent.Error()
				wantReason = "resident_reply_not_sent"
			}
			if message != wantMessage || detail.Reason != wantReason {
				t.Fatalf("error=%q (%q), want %q (%q)", message, detail.Reason, wantMessage, wantReason)
			}
			if paused := agenttest.QueueTest(t, s, c.ID).Paused; paused != (test.status == "failed") {
				t.Fatalf("queue paused=%v after %s", paused, status)
			}
			messages := agenttest.Transcript(t, s, c.ID)
			if len(messages) != test.messages {
				t.Fatalf("messages: %v", messages)
			}
			if test.name == "multiple sends" && !slices.Equal(messages, []string{"user:hello", "assistant:visible answer 1", "assistant:visible answer 2"}) {
				t.Fatalf("multiple sends were not preserved in order: %v", messages)
			}
			if slices.Contains(test.script, "react") {
				receipt, err := messaging.ReadMessageReactionCall(ctx, s.DB.Client, j.Turn, "react/c1")
				if err != nil || receipt.MessageID != incoming.MessageID || receipt.Emoji != "👍" {
					t.Fatalf("reaction was not saved: %v, %v", receipt, err)
				}
			}
			for _, message := range messages {
				if strings.Contains(message, "private") || strings.Contains(message, "reminder") {
					t.Fatalf("internal content leaked: %s", message)
				}
			}
		})
	}
}

func TestResidentExternalQuotedReplyFinishesNormally(t *testing.T) {
	const account, binding, nativeID = "one", "telegram-binding", "42"
	const request, reply = "Quote this message and reply with Got it", "Got it"
	const callID = "quoted-reply"
	ctx := t.Context()
	s := agenttest.New(t)
	clara, err := s.Conversations.Ensure(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	credential := []byte("credential")
	if err := s.DB.ChannelBinding.Create().SetID(binding).SetAccountID(account).SetPlatform("telegram").SetPeer("10").
		SetCredential(credential).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	metadata := &wire.InboundMetadata{NativeMessageID: nativeID}
	turn, err := s.Conversations.SendChannel(ctx, account, clara.ID, request, "incoming-quote", binding, nativeID, credential, nil, nil, metadata)
	if err != nil {
		t.Fatal(err)
	}
	incoming, err := s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("channel")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			for _, item := range call.Prompt {
				header, body, ok := chatlog.ModelInputHeader(item)
				if !ok || body != request {
					continue
				}
				if header.Channel != chatlog.ModelChannelReference(binding) || header.ID != chatlog.MessageReference(incoming) {
					t.Fatalf("incorrect quote target in model input: %+v", header)
				}
				input, err := json.Marshal(chatlog.SendOutput{Channel: header.Channel, Text: reply, ReplyTo: header.ID})
				if err != nil {
					t.Fatal(err)
				}
				return agenttest.ResidentPartsStream(
					agenttest.FixtureToolCall(callID, "clara__message__send", string(input)),
					model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
				), nil
			}
			return nil, errors.New("model did not receive the quote request")
		case 2:
			result, ok := agenttest.QuestionTestResults(call)[callID].(model.ToolResultOutputContentText)
			var receipt chatlog.SentMessage
			if !ok || json.Unmarshal([]byte(result.Text), &receipt) != nil || receipt.Status != "pending" {
				t.Fatalf("unexpected quoted send receipt: %+v", result)
			}
			return agenttest.ResidentTextStream(""), nil
		default:
			return nil, fmt.Errorf("unexpected model step %d after the visible reply", step)
		}
	}}
	s.Model = language
	if err := s.Execution.Execute(ctx, agenttest.NextJob(t, s, clara.ID), s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	finished, err := s.DB.Run.Get(ctx, turn)
	if err != nil || finished.State != run.StateCompleted || len(language.Calls) != 2 {
		t.Fatalf("quoted send did not complete without a finish tool: %v, model calls=%d, %v", finished, len(language.Calls), err)
	}
	sent, err := s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("assistant")).Only(ctx)
	if err != nil || sent.Body != reply || sent.ReplyTo != incoming.Key || sent.ChannelID != binding {
		t.Fatalf("unexpected visible reply: %v, %v", sent, err)
	}
	delivery, err := s.DB.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(turn)).Only(ctx)
	if err != nil || delivery.MessageID != sent.Key || delivery.ReplyKey != nativeID {
		t.Fatalf("quote did not reach the external delivery: %v, %v", delivery, err)
	}
}

func TestResidentReplyCorrectionSurvivesRestart(t *testing.T) {
	for _, reminded := range []bool{false, true} {
		t.Run(fmt.Sprintf("reminded=%v", reminded), func(t *testing.T) {
			s := agenttest.New(t)
			ctx := context.Background()
			c, err := s.Conversations.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			agenttest.SubmitTest(t, s, c.ID, "hello", "steer")
			j := agenttest.NextJob(t, s, c.ID)
			state, err := s.Execution.Begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Execution.Receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			state.Final, state.Complete = "private answer", true
			if reminded {
				if err := s.Execution.CheckReply(ctx, j, state); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Checkpoint.Save(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			language := &residentReplyModel{t: t, script: []string{"prose"}, wantReminder: true}
			s.Model = language
			if err := s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
				t.Fatal(err)
			}
			current, err := s.DB.Run.Get(ctx, j.Turn)
			if err != nil || current.State != "failed" {
				t.Fatalf("correction budget reset after restart: %v %v", current, err)
			}
			if language.calls != 1 || len(agenttest.Transcript(t, s, c.ID)) != 1 {
				t.Fatal("restart repeated correction or published private text")
			}
		})
	}
}

func TestResidentExplicitSilenceSurvivesRestart(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	c, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, c.ID, "hello", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	state.Final = "private prose from a prior step"
	state.StagedFinal = true
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	language := &agenttest.CapturedPromptModel{}
	s.Model = language
	if err := s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil {
		t.Fatal(err)
	}
	status, detail := string(current.State), current.Error
	if status != "completed" || detail != "" || len(language.Calls) != 0 {
		t.Fatalf("after restart: status=%q error=%q model calls=%d", status, detail, len(language.Calls))
	}
	if messages := agenttest.Transcript(t, s, c.ID); len(messages) != 1 || messages[0] != "user:hello" {
		t.Fatalf("restart added a message: %v", messages)
	}
}

func TestResidentReplyCorrectionTracksSteering(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, c.ID, "first", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Messages.SendOutput(ctx, "one", c.ID, j.Turn, "first", chatlog.SendOutput{Channel: "web", Text: "first reply"}); err != nil {
		t.Fatal(err)
	}
	second := agenttest.SubmitTest(t, s, c.ID, "second", "steer")
	if input, err := s.Execution.Receive(ctx, j, state); err != nil || len(input) != 1 {
		t.Fatalf("steering: %v %v", input, err)
	}
	state.Final, state.Complete = "unsent second reply", true
	if err := s.Execution.CheckReply(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if state.Complete || state.ReplyReminderFor == 0 {
		t.Fatal("earlier send incorrectly satisfied new input")
	}
	reminder := state.History[len(state.History)-1]
	if reminder.Role != model.MessageRoleUser || reminder.Metadata == nil || reminder.Metadata.Kind != "reply_reminder" || reminder.Metadata.TurnID != j.Turn {
		t.Fatalf("delivery reminder lost its runtime identity: %+v", reminder)
	}
	text, ok := model.AsMessagePart[model.TextPart](reminder.Content[0])
	secondMessage, err := chatlog.ReplyMessage(ctx, s.DB.Client, c.ID, second.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || !strings.Contains(text.Text, fmt.Sprintf("input %q from channel %q", chatlog.MessageReference(secondMessage), "web")) {
		t.Fatalf("delivery reminder points to the wrong input: %+v", reminder)
	}
	if _, err := s.Messages.SendOutput(ctx, "one", c.ID, j.Turn, "second", chatlog.SendOutput{Channel: "web", Text: "second reply"}); err != nil {
		t.Fatal(err)
	}
	state.Complete = true
	if err := s.Execution.CheckReply(ctx, j, state); err != nil || !state.Complete {
		t.Fatalf("sent reply requested another correction: %v", err)
	}
}

func TestResidentMessageSendIsExplicitMultipleAndIdempotent(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	earlier := agenttest.SubmitTest(t, s, c.ID, "earlier input", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	if _, err := s.Execution.Begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, c.ID, "newer input", "steer")
	if err := s.DB.ChannelBinding.Create().SetID("telegram").SetAccountID("one").SetPlatform("telegram").
		SetPeer("peer").SetCredential([]byte{1}).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		call string
		in   chatlog.SendOutput
	}{
		{"a", chatlog.SendOutput{Channel: "web", Text: "早呀"}},
		{"b", chatlog.SendOutput{Channel: "telegram", Text: "external"}},
		{"c", chatlog.SendOutput{Channel: "web", Text: "嗯？", ReplyTo: earlier.MessageID}},
		{"b", chatlog.SendOutput{Channel: "telegram", Text: "external"}},
	} {
		result, err := s.Messages.SendOutput(ctx, "one", c.ID, j.Turn, test.call, test.in)
		if err != nil {
			t.Fatal(err)
		}
		expected := "delivered"
		if test.in.Channel != "web" {
			expected = "pending"
		}
		if result.Status != expected {
			t.Fatalf("status %s", result.Status)
		}
		saved, err := chatlog.ReplyMessage(ctx, s.DB.Client, c.ID, result.ID)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Body != test.in.Text || saved.ReplyTo != test.in.ReplyTo {
			t.Fatalf("message %s = (%q, %q), want (%q, %q)", test.call, saved.Body, saved.ReplyTo, test.in.Text, test.in.ReplyTo)
		}
	}
	if _, err := s.Messages.SendOutput(ctx, "one", c.ID, j.Turn, "wrong-channel", chatlog.SendOutput{
		Channel: "telegram", Text: "wrong quote", ReplyTo: earlier.MessageID,
	}); err == nil {
		t.Fatal("quoted a Web message in an external channel")
	}
	if _, err := s.Messages.SendOutput(ctx, "one", c.ID, j.Turn, "b", chatlog.SendOutput{Channel: "web", Text: "changed"}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("changed idempotent input: %v", err)
	}
	if _, err := s.Messages.SendOutput(ctx, "two", c.ID, j.Turn, "other", chatlog.SendOutput{Channel: "web", Text: "cross account"}); err == nil {
		t.Fatal("cross account send")
	}
	agenttest.CountTest(t, 3, s.DB.Message.Query().Where(message.RoleEQ("assistant")))
	agenttest.CountTest(t, 1, s.DB.ChannelDelivery.Query())
}

func TestResidentNewRunsDoNotSnapshotLegacyPlanFlags(t *testing.T) {
	for _, kind := range []string{"direct", "queued", "internal"} {
		t.Run(kind, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := context.Background()
			c, err := s.Conversations.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Conversation.UpdateOneID(c.ID).SetPlanMode(true).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "direct":
				_, err = s.Conversations.Send(ctx, "one", c.ID, "user request", "", "direct", "user")
			case "internal":
				_, err = s.Conversations.Enqueue(ctx, "one", c.ID, "tick", "internal check", "internal")
			case "queued":
				if _, err := s.Conversations.ControlClara(ctx, "one", c.ID, "pause"); err != nil {
					t.Fatal(err)
				}
				input := agenttest.SubmitTest(t, s, c.ID, "queued request", "queue")
				if err := s.DB.Submission.Update().Where(submission.KeyEQ(input.MessageID)).SetPlanMode(true).Exec(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Conversations.ControlClara(ctx, "one", c.ID, "restart"); err != nil {
					t.Fatal(err)
				}
				err = s.Conversations.PromoteQueues(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			j := agenttest.NextJob(t, s, c.ID)
			if j.Plan {
				t.Fatalf("%s run reused a legacy plan flag", kind)
			}
		})
	}
}

func TestResidentSendReceiptRecoveredWithoutDuplicate(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, c.ID, "hello", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	const callID = "send-before-crash"
	const input = `{"channel":"web","text":"sent before crash","attachments":["local:///mnt/legacy.txt"]}`
	if err := s.Blobs.Write(ctx, "one", "/legacy.txt", []byte("legacy attachment"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: callID, ToolName: "clara__message__send", Input: input}}}}
	state.Effects = map[string]bool{callID: true}
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	result, err := s.Messages.SendTool(j, func() string { return "/mnt" }).Run(ctx, model.ToolCall{ID: callID, Input: input})
	if err != nil || result.IsError {
		t.Fatalf("send before recovery: %+v, %v", result, err)
	}
	s.Model = quietModel{}
	if err := s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.BodyEQ("sent before crash")))
	key := chatlog.OutputMessageKey(j.Turn, callID)
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.SendKeyEQ(key), message.AttachmentNotNil()))
	current, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || current.State != "completed" {
		t.Fatalf("recoverable send blocked: %v %v", current, err)
	}
}

func TestResidentRemovedQueueDoesNotBlockReset(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ControlClara(ctx, "one", c.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	submission := agenttest.SubmitTest(t, s, c.ID, "remove this", "queue")
	queue := agenttest.QueueTest(t, s, c.ID)
	if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, submission.MessageID, "remove", queue.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ControlClara(ctx, "one", c.ID, "reset"); err != nil {
		t.Fatal(err)
	}
}

type inspectedContextModel struct {
	quietModel
	seen bool
}

func (m *inspectedContextModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	raw, _ := json.Marshal(call.Prompt)
	if strings.Contains(string(raw), "obsolete-original-input") || !strings.Contains(string(raw), runevents.FoldNotice) || !strings.Contains(string(raw), "keep-current-input") || !strings.Contains(string(raw), "fold-result") {
		return nil, fmt.Errorf("incorrect recovered context: %s", raw)
	}
	m.seen = true
	return m.quietModel.Stream(ctx, call)
}

func TestPendingContextRewriteSurvivesCrashBeforeNextStep(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Create(ctx, "one", "rewrite", false)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := json.Marshal([]model.Message{model.NewUserMessage("obsolete-original-input")})
	if err := s.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(c.ID)).SetHistory(old).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, c.ID, "keep-current-input", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	editor := &contexttools.Editor{
		Persist: func(rewrite *checkpoint.Rewrite) error {
			state.Rewrite = rewrite
			return s.Checkpoint.Save(ctx, j, state)
		},
		Start: func(ctx context.Context, action string) (string, error) {
			return s.Context.StartRunOperation(ctx, j, action)
		},
		Fail: func(string) error { return errors.New("unexpected failure to stage the fold") },
	}
	editor.Observe(state.History)
	result, err := editor.Tools(demo.Fixture{})[1].Run(ctx, model.ToolCall{ID: "fold", Input: "{}"})
	if err != nil || result.IsError {
		t.Fatalf("fold: %+v %v", result, err)
	}
	if state.Rewrite == nil || state.Rewrite.Operation == "" {
		t.Fatal("fold activity was not staged with the replacement")
	}
	foldOperation := state.Rewrite.Operation
	orphanedOperation, err := s.Context.StartRunOperation(ctx, j, "compress")
	if err != nil {
		t.Fatal(err)
	}
	state.History = append(state.History,
		model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "fold", ToolName: "clara__context__fold", Input: "{}"}}},
		model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "fold", Output: model.ToolResultOutputContentText{Text: "fold-result"}}}},
	)
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	language := &inspectedContextModel{}
	s.Model = language
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if !language.seen {
		t.Fatal("recovered run did not invoke model")
	}
	for operation, want := range map[string]string{foldOperation: "completed", orphanedOperation: "interrupted"} {
		stored, err := s.DB.ContextOperation.Query().Where(contextoperation.KeyEQ(operation)).Only(ctx)
		if err != nil || string(stored.State) != want {
			t.Fatalf("operation %s = %v, want %q: %v", operation, stored, want, err)
		}
	}
}
