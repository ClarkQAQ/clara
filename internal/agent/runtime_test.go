package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"clara/internal/apperror"
	"clara/internal/channel/wire"
	"clara/internal/db/ent"
	"clara/internal/db/ent/agentcontext"
	"clara/internal/db/ent/channeldelivery"
	"clara/internal/db/ent/contextoperation"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/ent/residentretiredrun"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/submission"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestIndependentResidentRuntimeAndSilentCompletion(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Clara.Enqueue(ctx, "one", c.ID, "tick", "internal check", "silent-test"); err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, c.ID)
	countTest(t, 0, s.DB.Client.Run.Query().Where(run.IDEQ(j.turn), run.KindEQ(run.KindOrdinary)))
	s.Model = quietModel{}
	if err := s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	messages := transcript(t, s, c.ID)
	if len(messages) != 0 {
		t.Fatalf("internal prose became a message: %v", messages)
	}
	finished, err := s.DB.Client.Run.Get(ctx, j.turn)
	if err != nil || finished.State != run.StateCompleted || finished.Kind != run.KindClara {
		t.Fatalf("resident run did not complete: %v %v", finished, err)
	}
}

type quietModel struct{ Demo }

func TestResidentReadReceiptRequiresCommittedInput(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprintf("conflict=%v", conflict), func(t *testing.T) {
			s := testService(t)
			ctx := context.Background()
			c, err := s.Clara.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			input := submitTest(t, s, c.ID, "read me", "steer")
			j := nextJob(t, s, c.ID)
			state, err := s.begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			check := func(want string) {
				t.Helper()
				saved, err := replyMessage(ctx, s.DB.Client, c.ID, input.MessageID)
				if err != nil || saved.DeliveryState != want {
					t.Fatalf("delivery state = %v, want %q: %v", saved, want, err)
				}
			}
			check("")
			notification := s.DB.Event.Query().Where(event.KindEQ("message"), event.BodyEQ(input.MessageID))
			countTest(t, 0, notification.Clone())
			if conflict {
				state.ContextVersion--
			}
			_, err = s.receive(ctx, j, state)
			if conflict {
				if !errors.Is(err, ErrBusy) {
					t.Fatalf("expected context conflict: %v", err)
				}
				check("")
				countTest(t, 0, notification.Clone())
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			check("read")
			countTest(t, 1, notification.Clone())
		})
	}
}

func TestResidentPromptWindowSurvivesRecoveryAndPause(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	resident, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	submission := submitTest(t, s, resident.ID, "retained message", "steer")
	j := nextJob(t, s, resident.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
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
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	resumed, err := s.begin(ctx, j)
	if err != nil || !bytes.Equal(resumed.PromptWindow, state.PromptWindow) || !window.Matches(resumed.History) {
		t.Fatalf("recovery lost the matching window: %v", err)
	}
	if _, err := s.ControlClara(ctx, "one", resident.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	paused, err := workingContext(ctx, s.DB.Client, resident.ID)
	if err != nil || !bytes.Equal(paused.PromptWindow, state.PromptWindow) {
		t.Fatalf("pause changed the prompt window: %v", err)
	}
	if _, err := s.ControlClara(ctx, "one", resident.ID, "reset"); err != nil {
		t.Fatal(err)
	}
	reset, err := workingContext(ctx, s.DB.Client, resident.ID)
	if err != nil || len(reset.PromptWindow) != 0 || string(reset.History) != "[]" {
		t.Fatalf("reset kept prompt state: %+v %v", reset, err)
	}
	page, err := s.Recall(ctx, "one", resident.ID, MessageSearch{Message: submission.MessageID})
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Text != "retained message" {
		t.Fatalf("reset removed permanent input: %+v %v", page, err)
	}
}

func (quietModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	return residentTextStream("internal reasoning prose"), nil
}

func residentTextStream(text string) model.StreamResponse {
	finish := model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop}
	if text == "" {
		return residentPartsStream(finish)
	}
	return residentPartsStream(
		model.StreamPart{Type: model.StreamPartTypeTextStart, ID: "text"},
		model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "text", Delta: text},
		model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "text"},
		finish,
	)
}

func residentPartsStream(parts ...model.StreamPart) model.StreamResponse {
	return func(yield func(model.StreamPart) bool) {
		for _, part := range parts {
			if !yield(part) {
				return
			}
		}
	}
}

type residentReplyModel struct {
	Demo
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
	if !strings.Contains(string(raw), "Every answer, acknowledgement") {
		m.t.Fatal("missing communication instructions")
	}
	found := false
	for _, info := range call.Tools {
		if info.GetName() == finishSilentlyToolName {
			m.t.Fatal("retired finish tool was exposed to the model")
		}
		found = found || info.GetName() == "message_send"
	}
	if !found {
		m.t.Fatal("message_send not exposed to model")
	}
	step := m.script[m.calls]
	m.calls++
	switch step {
	case "prose":
		m.wantReminder = true
		return residentTextStream("private answer that was never sent"), nil
	case "silent":
		return residentTextStream(""), nil
	case "react":
		for _, item := range call.Prompt {
			header, _, ok := modelInputHeader(item)
			if !ok || header.event != "user" || header.id == "" {
				continue
			}
			emoji := "👍"
			input, err := json.Marshal(messageReactionInput{MessageID: header.id, Emoji: &emoji})
			if err != nil {
				return nil, err
			}
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "react", ToolCallName: messageReactionTool, ToolCallInput: string(input)},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		return nil, errors.New("model did not receive the message to react to")
	default:
		input, _ := json.Marshal(SendOutput{Channel: step, Text: fmt.Sprintf("visible answer %d", m.calls)})
		return residentPartsStream(
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: fmt.Sprintf("send-%d", m.calls), ToolCallName: "message_send", ToolCallInput: string(input)},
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
			s := testService(t)
			ctx := context.Background()
			c, err := s.Clara.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			incoming := submitTest(t, s, c.ID, "hello", "steer")
			j := nextJob(t, s, c.ID)
			j.plan = test.plan
			language := &residentReplyModel{t: t, script: test.script}
			s.Model = language
			if err := s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply); err != nil {
				t.Fatal(err)
			}
			current, err := s.DB.Client.Run.Get(ctx, j.turn)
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
				wantMessage = errMessageNotSent.Error()
				wantReason = "resident_reply_not_sent"
			}
			if message != wantMessage || detail.Reason != wantReason {
				t.Fatalf("error=%q (%q), want %q (%q)", message, detail.Reason, wantMessage, wantReason)
			}
			if paused := queueTest(t, s, c.ID).Paused; paused != (test.status == "failed") {
				t.Fatalf("queue paused=%v after %s", paused, status)
			}
			messages := transcript(t, s, c.ID)
			if len(messages) != test.messages {
				t.Fatalf("messages: %v", messages)
			}
			if test.name == "multiple sends" && !slices.Equal(messages, []string{"user:hello", "assistant:visible answer 1", "assistant:visible answer 2"}) {
				t.Fatalf("multiple sends were not preserved in order: %v", messages)
			}
			if slices.Contains(test.script, "react") {
				receipt, err := readMessageReactionCall(ctx, s.DB.Client, j.turn, "react")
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
	const request, reply = "Quote this message and reply with Got it", "Got it."
	const callID = "quoted-reply"
	ctx := t.Context()
	s := testService(t)
	clara, err := s.Clara.Ensure(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	credential := []byte("credential")
	if err := s.DB.ChannelBinding.Create().SetID(binding).SetAccountID(account).SetPlatform("telegram").SetPeer("10").
		SetCredential(credential).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	metadata := &wire.InboundMetadata{NativeMessageID: nativeID}
	turn, err := s.Clara.SendChannel(ctx, account, clara.ID, request, "incoming-quote", binding, nativeID, credential, nil, nil, metadata)
	if err != nil {
		t.Fatal(err)
	}
	incoming, err := s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("channel")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			for _, item := range call.Prompt {
				header, body, ok := modelInputHeader(item)
				if !ok || body != request {
					continue
				}
				if header.channel != modelChannelReference(binding) || header.id != messageReference(incoming) {
					t.Fatalf("incorrect quote target in model input: %+v", header)
				}
				input, err := json.Marshal(SendOutput{Channel: header.channel, Text: reply, ReplyTo: header.id})
				if err != nil {
					t.Fatal(err)
				}
				return residentPartsStream(
					model.StreamPart{Type: model.StreamPartTypeToolCall, ID: callID, ToolCallName: "message_send", ToolCallInput: string(input)},
					model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
				), nil
			}
			return nil, errors.New("model did not receive the quote request")
		case 2:
			result, ok := questionTestResults(call)[callID].(model.ToolResultOutputContentText)
			var receipt SentMessage
			if !ok || json.Unmarshal([]byte(result.Text), &receipt) != nil || receipt.Status != "pending" {
				t.Fatalf("unexpected quoted send receipt: %+v", result)
			}
			return residentTextStream(""), nil
		default:
			return nil, fmt.Errorf("unexpected model step %d after the visible reply", step)
		}
	}}
	s.Model = language
	if err := s.execute(ctx, nextJob(t, s, clara.ID), s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	finished, err := s.DB.Run.Get(ctx, turn)
	if err != nil || finished.State != run.StateCompleted || len(language.calls) != 2 {
		t.Fatalf("quoted send did not complete without a finish tool: %v, model calls=%d, %v", finished, len(language.calls), err)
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
			s := testService(t)
			ctx := context.Background()
			c, err := s.Clara.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			submitTest(t, s, c.ID, "hello", "steer")
			j := nextJob(t, s, c.ID)
			state, err := s.begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			state.Final, state.Complete = "private answer", true
			if reminded {
				if err := s.Clara.checkReply(ctx, j, state); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.save(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			language := &residentReplyModel{t: t, script: []string{"prose"}, wantReminder: true}
			s.Model = language
			if err := s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply); err != nil {
				t.Fatal(err)
			}
			current, err := s.DB.Client.Run.Get(ctx, j.turn)
			if err != nil || current.State != "failed" {
				t.Fatalf("correction budget reset after restart: %v %v", current, err)
			}
			if language.calls != 1 || len(transcript(t, s, c.ID)) != 1 {
				t.Fatal("restart repeated correction or published private text")
			}
		})
	}
}

func TestResidentExplicitSilenceSurvivesRestart(t *testing.T) {
	for _, test := range []struct {
		name   string
		legacy bool
	}{
		{name: "legacy finish tool", legacy: true},
		{name: "empty provider stop"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := testService(t)
			ctx := t.Context()
			c, err := s.Clara.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			submitTest(t, s, c.ID, "hello", "steer")
			j := nextJob(t, s, c.ID)
			state, err := s.begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			if test.legacy {
				const call = "finish-before-crash"
				state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
					model.TextPart{Text: "private text"},
					model.ToolCallPart{ToolCallID: call, ToolName: finishSilentlyToolName, Input: `{}`},
				}}}
				state.Results = map[string]model.Message{call: {Role: model.MessageRoleTool, Content: []model.MessagePart{
					model.ToolResultPart{ToolCallID: call, Output: model.ToolResultOutputContentText{Text: "Finished silently."}},
				}}}
				state.Complete = true
			} else {
				state.Final = "private prose from a prior step"
				state.StagedFinal = true
			}
			if err := s.save(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			language := &capturedPromptModel{}
			s.Model = language
			if err := s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply); err != nil {
				t.Fatal(err)
			}
			current, err := s.DB.Client.Run.Get(ctx, j.turn)
			if err != nil {
				t.Fatal(err)
			}
			status, detail := string(current.State), current.Error
			if status != "completed" || detail != "" || len(language.calls) != 0 {
				t.Fatalf("after restart: status=%q error=%q model calls=%d", status, detail, len(language.calls))
			}
			if messages := transcript(t, s, c.ID); len(messages) != 1 || messages[0] != "user:hello" {
				t.Fatalf("restart added a message: %v", messages)
			}
		})
	}
}

func TestResidentReplyCorrectionTracksSteering(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, c.ID, "first", "steer")
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Clara.SendOutput(ctx, "one", c.ID, j.turn, "first", SendOutput{Channel: "web", Text: "first reply"}); err != nil {
		t.Fatal(err)
	}
	second := submitTest(t, s, c.ID, "second", "steer")
	if input, err := s.receive(ctx, j, state); err != nil || len(input) != 1 {
		t.Fatalf("steering: %v %v", input, err)
	}
	state.Final, state.Complete = "unsent second reply", true
	if err := s.Clara.checkReply(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if state.Complete || state.ReplyReminderFor == 0 {
		t.Fatal("earlier send incorrectly satisfied new input")
	}
	reminder := state.History[len(state.History)-1]
	if reminder.Role != model.MessageRoleUser || reminder.Metadata == nil || reminder.Metadata.Kind != "reply_reminder" || reminder.Metadata.TurnID != j.turn {
		t.Fatalf("delivery reminder lost its runtime identity: %+v", reminder)
	}
	text, ok := model.AsMessagePart[model.TextPart](reminder.Content[0])
	secondMessage, err := replyMessage(ctx, s.DB.Client, c.ID, second.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || !strings.Contains(text.Text, fmt.Sprintf("input %q from channel %q", messageReference(secondMessage), "web")) {
		t.Fatalf("delivery reminder points to the wrong input: %+v", reminder)
	}
	if _, err := s.Clara.SendOutput(ctx, "one", c.ID, j.turn, "second", SendOutput{Channel: "web", Text: "second reply"}); err != nil {
		t.Fatal(err)
	}
	state.Complete = true
	if err := s.Clara.checkReply(ctx, j, state); err != nil || !state.Complete {
		t.Fatalf("sent reply requested another correction: %v", err)
	}
}

func TestResidentMessageSendIsExplicitMultipleAndIdempotent(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	earlier := submitTest(t, s, c.ID, "earlier input", "steer")
	j := nextJob(t, s, c.ID)
	if _, err := s.begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, c.ID, "newer input", "steer")
	if err := s.DB.ChannelBinding.Create().SetID("telegram").SetAccountID("one").SetPlatform("telegram").
		SetPeer("peer").SetCredential([]byte{1}).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		call string
		in   SendOutput
	}{
		{"a", SendOutput{Channel: "web", Text: "hello"}},
		{"b", SendOutput{Channel: "telegram", Text: "external"}},
		{"c", SendOutput{Channel: "web", Text: "about the earlier input", ReplyTo: earlier.MessageID}},
		{"b", SendOutput{Channel: "telegram", Text: "external"}},
	} {
		result, err := s.Clara.SendOutput(ctx, "one", c.ID, j.turn, test.call, test.in)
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
		saved, err := replyMessage(ctx, s.DB.Client, c.ID, result.ID)
		if err != nil || saved.ReplyTo != test.in.ReplyTo {
			t.Fatalf("reply_to for %s = %q, want %q: %v", test.call, saved.ReplyTo, test.in.ReplyTo, err)
		}
	}
	if _, err := s.Clara.SendOutput(ctx, "one", c.ID, j.turn, "wrong-channel", SendOutput{
		Channel: "telegram", Text: "wrong quote", ReplyTo: earlier.MessageID,
	}); err == nil {
		t.Fatal("quoted a Web message in an external channel")
	}
	if _, err := s.Clara.SendOutput(ctx, "one", c.ID, j.turn, "b", SendOutput{Channel: "web", Text: "changed"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed idempotent input: %v", err)
	}
	if _, err := s.Clara.SendOutput(ctx, "two", c.ID, j.turn, "other", SendOutput{Channel: "web", Text: "cross account"}); err == nil {
		t.Fatal("cross account send")
	}
	countTest(t, 3, s.DB.Message.Query().Where(message.RoleEQ("assistant")))
	countTest(t, 1, s.DB.ChannelDelivery.Query())
}

func TestLargeTranscriptHasIndependentBoundedContextAndRecall(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, err := s.Create(ctx, "one", "large", false)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("\u5386\u53f2\u6b63\u6587", 4000)
	history := []model.Message{model.NewUserMessage("old question"), {Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "old answer"}}}, model.NewUserMessage("current question")}
	raw, _ := json.Marshal(history)
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		for base := 1; base <= 10000; base += 100 {
			batch := make([]*ent.MessageCreate, 0, 100)
			for i := base; i < base+100; i++ {
				row := tx.Message.Create().SetKey(fmt.Sprintf("historic-%d", i)).SetConversationID(c.ID).SetTurnID("").
					SetRole("user").SetBody(fmt.Sprintf("visible message %d", i)).SetCreatedAt(int64(i))
				if i == 9 || i == 11 {
					row.SetChannelID("other-channel")
				}
				batch = append(batch, row)
			}
			if err := tx.Message.CreateBulk(batch...).Exec(ctx); err != nil {
				return err
			}
		}
		if err := tx.Message.Create().SetKey("long").SetConversationID(c.ID).SetTurnID("").SetRole("assistant").
			SetBody(long).SetCreatedAt(10001).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Event.Create().SetConversationID(c.ID).SetTurnID("").SetKind("reasoning.text").
			SetBody("secret tool thought").SetCreatedAt(1).Exec(ctx); err != nil {
			return err
		}
		return tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(c.ID)).SetHistory(raw).Exec(ctx)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Fold(ctx, "one", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Compress(ctx, "one", c.ID); err != nil {
		t.Fatal(err)
	}
	if detail, _ := apperror.Details(s.Fold(ctx, "one", c.ID)); detail.Reason != "context_fold_empty" {
		t.Fatalf("compacted history should have no further exchanges to fold: %+v", detail)
	}
	page, err := s.Recall(ctx, "one", c.ID, MessageSearch{Query: "visible message 1", Limit: 30})
	if err != nil || len(page.Messages) != 30 || !page.HasMore {
		t.Fatalf("recall %d %v", len(page.Messages), err)
	}
	hidden, err := s.Recall(ctx, "one", c.ID, MessageSearch{Query: "secret tool thought", Scope: "all"})
	if err != nil || len(hidden.Messages) != 0 {
		t.Fatalf("hidden data leaked: %+v %v", hidden, err)
	}
	foreign, err := s.Recall(ctx, "two", c.ID, MessageSearch{Scope: "all"})
	if err != nil || len(foreign.Messages) != 0 {
		t.Fatalf("account data leaked: %+v %v", foreign, err)
	}
	center, err := s.Recall(ctx, "one", c.ID, MessageSearch{Message: "historic-10", Channel: "web"})
	if err != nil || len(center.Messages) != 1 {
		t.Fatalf("anchor: %+v %v", center, err)
	}
	sequence := center.Messages[0].Sequence
	for _, check := range []struct {
		search MessageSearch
		want   []string
	}{
		{MessageSearch{Before: sequence, Limit: 2}, []string{"historic-9", "historic-8"}},
		{MessageSearch{After: sequence, Limit: 2}, []string{"historic-11", "historic-12"}},
		{MessageSearch{Scope: "all", Before: sequence, Limit: 2}, []string{"historic-9", "historic-8"}},
		{MessageSearch{Scope: "all", After: sequence, Limit: 2}, []string{"historic-11", "historic-12"}},
		{MessageSearch{Channel: "web", Before: sequence, Limit: 2}, []string{"historic-8", "historic-7"}},
		{MessageSearch{Channel: "web", After: sequence, Limit: 2}, []string{"historic-12", "historic-13"}},
		{MessageSearch{Around: sequence, Limit: 3}, []string{"historic-9", "historic-10", "historic-11"}},
	} {
		got, err := s.Recall(ctx, "one", c.ID, check.search)
		if err != nil || len(got.Messages) != len(check.want) || !got.HasMore {
			t.Fatalf("page %+v: %+v %v", check.search, got, err)
		}
		for index, want := range check.want {
			if got.Messages[index].ID != want {
				t.Fatalf("page %+v row %d: got %s, want %s", check.search, index, got.Messages[index].ID, want)
			}
		}
	}
	foreign, err = s.Recall(ctx, "two", "", MessageSearch{Scope: "all", Message: "historic-10"})
	if err != nil || len(foreign.Messages) != 0 {
		t.Fatalf("foreign message ID leaked: %+v %v", foreign, err)
	}
	var restored strings.Builder
	offset := 0
	for {
		page, err := s.Recall(ctx, "one", c.ID, MessageSearch{Message: "long", Offset: offset})
		if err != nil || len(page.Messages) != 1 {
			t.Fatalf("segment: %+v %v", page, err)
		}
		restored.WriteString(page.Messages[0].Text)
		offset = page.Messages[0].NextOffset
		if offset == 0 {
			break
		}
	}
	if restored.String() != long {
		t.Fatal("long message was irreversibly truncated")
	}
	branch, err := s.Branch(ctx, "one", c.ID, "full copy", "")
	if err != nil {
		t.Fatal(err)
	}
	countTest(t, 10001, s.DB.Message.Query().Where(message.ConversationIDEQ(branch.ID)))
	countTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(branch.ID),
		message.IDEQ(branch.BranchAfterMessageSequence), message.KeyEQ(branchMessageKey(branch.ID, "long"))))
	submitTest(t, s, c.ID, "next", "steer")
	state, err := s.begin(ctx, nextJob(t, s, c.ID))
	if err != nil || len(state.History) > 3 {
		t.Fatalf("loaded transcript as context: %+v %v", state, err)
	}
	countTest(t, 10002, s.DB.Message.Query().Where(message.ConversationIDEQ(c.ID)))
}

func TestContextRewritePreservesCurrentToolsAndNewInput(t *testing.T) {
	history := []model.Message{model.NewUserMessage("old"), model.NewUserMessage("current")}
	editor := &contextEditor{}
	editor.prepare(history)
	tools := editor.tools(Demo{})
	if _, err := tools[1].Run(context.Background(), model.ToolCall{ID: "fold", Input: "{}"}); err != nil {
		t.Fatal(err)
	}
	history = append(history, model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "fold", ToolName: "fold_context", Input: "{}"}}}, model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "fold", Output: model.ToolResultOutputContentText{Text: "done"}}}}, model.NewUserMessage("new steering"))
	rewritten, changed := editor.prepare(history)
	if !changed || len(rewritten) != 5 {
		t.Fatalf("rewrite dropped tail: %+v", rewritten)
	}
	if text, _ := model.AsMessagePart[model.TextPart](rewritten[4].Content[0]); text.Text != "new steering" {
		t.Fatal("steering lost")
	}
}

func TestGoalTurnAndTokenBudgets(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		turns, tokens, used, consumed int64
		exhausted                     bool
	}{
		{name: "unspecified budgets", used: 101, consumed: 100001},
		{name: "explicit high turn budget", turns: 102, used: 101},
		{name: "existing turn budget reached", turns: 5, used: 5, exhausted: true},
		{name: "only token budget reached", tokens: 10, consumed: 10, exhausted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testService(t)
			ctx := t.Context()
			chat := ordinaryTest(t, s)
			started, err := s.SetGoal(ctx, "one", chat.ID, "start", "Continue working", tc.turns, tc.tokens)
			if err != nil {
				t.Fatal(err)
			}
			if started.TurnBudget != tc.turns || started.TokenBudget != tc.tokens {
				t.Fatalf("unexpected budgets: %+v", started)
			}
			if err := s.DB.Goal.UpdateOneID(started.ID).SetTurnsUsed(tc.used).SetTokensUsed(tc.consumed).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.tickGoals(ctx); err != nil {
				t.Fatal(err)
			}
			current, err := s.Goal(ctx, "one", chat.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.exhausted {
				if current.State != "budget_exhausted" || current.TurnsUsed != tc.used {
					t.Fatalf("expected the goal to stop at its budget: %+v", current)
				}
			} else if current.State != "active" || current.TurnsUsed != tc.used+1 {
				t.Fatalf("expected the next goal turn to be queued: %+v", current)
			}
		})
	}
}

func TestOnlyOrdinaryConversationsCanRunGoals(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	resident, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlanMode(ctx, "one", resident.ID, true); !errors.Is(err, ErrNotOrdinary) {
		t.Fatalf("resident plan mode: %v", err)
	}
	if _, err := s.SetGoal(ctx, "one", resident.ID, "start", "objective", 2, 0); !errors.Is(err, ErrNotOrdinary) {
		t.Fatalf("resident goal: %v", err)
	}
	if _, err := s.Send(ctx, "one", resident.ID, "objective", "", "goal:0", "goal"); !errors.Is(err, ErrNotOrdinary) {
		t.Fatalf("resident goal dispatch: %v", err)
	}
	if _, err := s.Clara.Enqueue(ctx, "one", resident.ID, "goal", "objective", "goal:0"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("resident goal event: %v", err)
	}
	// Even if an old database row is present, the scheduler only dispatches
	// ordinary conversations.
	if err := s.DB.Goal.Create().SetID("old-goal").SetConversationID(resident.ID).
		SetObjective("old objective").SetState("active").SetTurnBudget(2).SetTokenBudget(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	c, err := s.Create(ctx, "one", "Ordinary goal", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGoal(ctx, "one", c.ID, "start", "objective", 2, 0); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.tickGoals(ctx); err != nil {
			t.Fatal(err)
		}
	}
	updated, err := s.Goal(ctx, "one", c.ID)
	if err != nil || updated.TurnsUsed != 1 {
		t.Fatalf("ordinary goal: %+v %v", updated, err)
	}
	countTest(t, 2, s.DB.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ("goal.changed")))
	countTest(t, 0, s.DB.Client.Run.Query().Where(run.ConversationIDEQ(resident.ID), run.KindEQ(run.KindClara)))
}

func TestRetiredResidentModesRecoverWithoutModelAndRetainUnreadInput(t *testing.T) {
	for _, tc := range []struct {
		name, reason, wantState string
		paused, uncertain       bool
		wantQueuePaused         bool
	}{
		{name: "queued plan while paused", reason: "plan", wantState: "stopped", paused: true, wantQueuePaused: true},
		{name: "running mixed goal", reason: "goal", wantState: "stopped"},
		{name: "paused goal with unknown side effect", reason: "goal", wantState: "interrupted", paused: true, uncertain: true, wantQueuePaused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testService(t)
			s.Model = nil
			ctx := context.Background()
			c, err := s.Clara.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			input := submitTest(t, s, c.ID, "retained user input", "steer")
			j := nextJob(t, s, c.ID)
			if tc.reason == "goal" {
				state, err := s.begin(ctx, j)
				if err != nil {
					t.Fatal(err)
				}
				if tc.uncertain {
					state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
						model.ToolCallPart{ToolCallID: "unknown", ToolName: "exec_command", Input: `{"cmd":"echo unknown"}`},
					}}}
					state.Effects = map[string]bool{"unknown": true}
					if err := s.save(ctx, j, state); err != nil {
						t.Fatal(err)
					}
				}
				if err := seedRetiredGoal(t, s, c.ID, j.turn, "legacy-goal"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.paused {
				if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
					if err := tx.Conversation.UpdateOneID(c.ID).SetPaused(true).Exec(ctx); err != nil {
						return err
					}
					return tx.ResidentAgent.Update().Where(residentagent.ConversationIDEQ(c.ID)).SetPaused(true).Exec(ctx)
				}); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.DB.ResidentRetiredRun.Create().SetRunID(j.turn).SetReason(residentretiredrun.Reason(tc.reason)).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.Clara.dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			s.Clara.workers.Wait()
			current, err := s.DB.Client.Run.Get(ctx, j.turn)
			if err != nil || string(current.State) != tc.wantState || current.Acknowledged {
				t.Fatalf("retired run: %v %v", current, err)
			}
			queue := queueTest(t, s, c.ID)
			if queue.Paused != tc.wantQueuePaused || len(queue.Messages) != 1 || queue.Messages[0].ID != input.MessageID {
				t.Fatalf("unread input or queue state was lost: %+v", queue)
			}
			if got := transcript(t, s, c.ID); len(got) != 1 || got[0] != "user:retained user input" {
				t.Fatalf("permanent transcript changed: %v", got)
			}
		})
	}
}

func seedRetiredGoal(t *testing.T, s *Service, conversation, turn, key string) error {
	t.Helper()
	ctx := t.Context()
	owner, err := residentIdentity(ctx, s.DB.Client, conversation)
	if err != nil {
		return err
	}
	return s.DB.ResidentEvent.Create().SetKey(key).SetAgentID(owner).SetRunID(turn).SetKind("goal").
		SetBody("retired objective").SetDelivered(true).SetCreatedAt(1).Exec(ctx)
}

func TestResidentGoalRetirementDoesNotTurnNewInputIntoSteering(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, c.ID, "fresh user input", "steer")
	j := nextJob(t, s, c.ID)
	if err := seedRetiredGoal(t, s, c.ID, j.turn, "retired"); err != nil {
		t.Fatal(err)
	}
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := s.receive(ctx, j, state)
	if err != nil || len(inputs) != 1 || inputs[0].Metadata.Kind != "user" {
		t.Fatalf("retired goal affected fresh user input: %+v %v", inputs, err)
	}
}

func TestResidentNewRunsDoNotSnapshotLegacyPlanFlags(t *testing.T) {
	for _, kind := range []string{"direct", "queued", "internal"} {
		t.Run(kind, func(t *testing.T) {
			s := testService(t)
			ctx := context.Background()
			c, err := s.Clara.Ensure(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Conversation.UpdateOneID(c.ID).SetPlanMode(true).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "direct":
				_, err = s.Send(ctx, "one", c.ID, "user request", "", "direct", "user")
			case "internal":
				_, err = s.Clara.Enqueue(ctx, "one", c.ID, "tick", "internal check", "internal")
			case "queued":
				if _, err := s.ControlClara(ctx, "one", c.ID, "pause"); err != nil {
					t.Fatal(err)
				}
				input := submitTest(t, s, c.ID, "queued request", "queue")
				if err := s.DB.Submission.Update().Where(submission.KeyEQ(input.MessageID)).SetPlanMode(true).Exec(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := s.ControlClara(ctx, "one", c.ID, "restart"); err != nil {
					t.Fatal(err)
				}
				err = s.promoteQueues(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			j := nextJob(t, s, c.ID)
			if j.plan {
				t.Fatalf("%s run reused a legacy plan flag", kind)
			}
		})
	}
}

func TestResidentSendReceiptRecoveredWithoutDuplicate(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, c.ID, "hello", "steer")
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	const callID = "send-before-crash"
	const input = `{"channel":"web","text":"sent before crash","attachments":["local:///mnt/space/legacy.txt"]}`
	if err := s.Blobs.Write(ctx, "one", "/legacy.txt", []byte("legacy attachment"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: callID, ToolName: "message_send", Input: input}}}}
	state.Effects = map[string]bool{callID: true}
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	result, err := s.Clara.sendTool(j, func() string { return "/mnt/space" }).Run(ctx, model.ToolCall{ID: callID, Input: input})
	if err != nil || result.IsError {
		t.Fatalf("send before recovery: %+v, %v", result, err)
	}
	s.Model = quietModel{}
	if err := s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.BodyEQ("sent before crash")))
	key, _ := outputMessageKeys(j.turn, callID)
	countTest(t, 1, s.DB.Message.Query().Where(message.SendKeyEQ(key), message.AttachmentNotNil()))
	current, err := s.DB.Client.Run.Get(ctx, j.turn)
	if err != nil || current.State != "completed" {
		t.Fatalf("recoverable send blocked: %v %v", current, err)
	}
}

func TestResidentRemovedQueueDoesNotBlockReset(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControlClara(ctx, "one", c.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	submission := submitTest(t, s, c.ID, "remove this", "queue")
	queue := queueTest(t, s, c.ID)
	if _, err := s.ChangeQueue(ctx, "one", c.ID, submission.MessageID, "remove", queue.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControlClara(ctx, "one", c.ID, "reset"); err != nil {
		t.Fatal(err)
	}
}

type inspectedContextModel struct {
	quietModel
	seen bool
}

func (m *inspectedContextModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	raw, _ := json.Marshal(call.Prompt)
	if strings.Contains(string(raw), "obsolete-original-input") || !strings.Contains(string(raw), foldNotice) || !strings.Contains(string(raw), "keep-current-input") || !strings.Contains(string(raw), "fold-result") {
		return nil, fmt.Errorf("incorrect recovered context: %s", raw)
	}
	m.seen = true
	return m.quietModel.Stream(ctx, call)
}

func TestPendingContextRewriteSurvivesCrashBeforeNextStep(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, err := s.Create(ctx, "one", "rewrite", false)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := json.Marshal([]model.Message{model.NewUserMessage("obsolete-original-input")})
	if err := s.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(c.ID)).SetHistory(old).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, c.ID, "keep-current-input", "steer")
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	editor := &contextEditor{
		persist: func(rewrite *contextRewrite) error { state.Rewrite = rewrite; return s.save(ctx, j, state) },
		start: func(ctx context.Context, action string) (string, error) {
			return s.startRunContextOperation(ctx, j, action)
		},
		fail: func(string) error { return errors.New("unexpected failure to stage the fold") },
	}
	editor.observe(state.History)
	result, err := editor.tools(Demo{})[1].Run(ctx, model.ToolCall{ID: "fold", Input: "{}"})
	if err != nil || result.IsError {
		t.Fatalf("fold: %+v %v", result, err)
	}
	if state.Rewrite == nil || state.Rewrite.Operation == "" {
		t.Fatal("fold activity was not staged with the replacement")
	}
	foldOperation := state.Rewrite.Operation
	orphanedOperation, err := s.startRunContextOperation(ctx, j, "compress")
	if err != nil {
		t.Fatal(err)
	}
	state.History = append(state.History,
		model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "fold", ToolName: "fold_context", Input: "{}"}}},
		model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "fold", Output: model.ToolResultOutputContentText{Text: "fold-result"}}}},
	)
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	language := &inspectedContextModel{}
	s.Model = language
	if err := s.run(ctx, j); err != nil {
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

func TestRuntimesShareExecutionAndAccountLimits(t *testing.T) {
	s := testService(t)
	s.MaxTurns = 1
	ctx := context.Background()
	ordinary, err := s.Create(ctx, "one", "ordinary", false)
	if err != nil {
		t.Fatal(err)
	}
	resident, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, ordinary.ID, "ordinary input", "steer")
	submitTest(t, s, resident.ID, "resident input", "steer")
	ordinaryJob := nextJob(t, s, ordinary.ID)
	residentJob := nextJob(t, s, resident.ID)
	_, cancel, ok := s.acquire(ctx, ordinaryJob)
	if !ok {
		t.Fatal("ordinary runtime could not acquire slot")
	}
	if _, _, ok := s.acquire(ctx, residentJob); ok {
		t.Fatal("resident runtime exceeded shared limit")
	}
	s.release(ordinaryJob, cancel)
	_, cancel, ok = s.acquire(ctx, residentJob)
	if !ok {
		t.Fatal("resident runtime did not receive released slot")
	}
	s.release(residentJob, cancel)
	s.QuotaConcurrentTurns = 2
	extra, err := s.Create(ctx, "one", "extra", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", extra.ID, SubmitInput{Text: "over quota"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("account quota excluded one runtime: %v", err)
	}
}
