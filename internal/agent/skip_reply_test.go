package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"clara/internal/channel/wire"
	"clara/internal/db/ent/channeldelivery"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/pkg/model"
)

const skipReplyTestTool = "skip_reply"
const noReplyTestMessage = "别回复这条消息!"

func newSkipReplyCase(t *testing.T) (*Service, string) {
	t.Helper()
	s := testService(t)
	clara, err := s.Clara.Ensure(t.Context(), "one")
	if err != nil {
		t.Fatal(err)
	}
	return s, clara.ID
}

func submitSkipReplyTestInput(t *testing.T, s *Service, chat, platform, text string) string {
	t.Helper()
	if platform == "web" {
		submitTest(t, s, chat, text, "steer")
		return "user"
	}
	credential := []byte("fixture")
	if err := s.DB.ChannelBinding.Create().SetID("telegram").SetAccountID("one").SetPlatform("telegram").
		SetPeer("17").SetCredential(credential).SetCredentialHash("telegram").SetEnabled(true).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	metadata := &wire.InboundMetadata{NativeMessageID: "41"}
	if _, err := s.Clara.SendChannel(t.Context(), "one", chat, text, "read-this", "telegram", "41", credential, nil, nil, metadata); err != nil {
		t.Fatal(err)
	}
	return "channel"
}

func skipReplyTestHeader(t *testing.T, call model.Call, text string) messageHeader {
	t.Helper()
	for _, item := range call.Prompt {
		header, body, ok := modelInputHeader(item)
		if ok && header.id != "" && body == text {
			return header
		}
	}
	t.Fatalf("model did not receive the message %q", text)
	return messageHeader{}
}

func skipReplyTestCall(t *testing.T, id, name string, args any) model.StreamPart {
	t.Helper()
	input, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return model.StreamPart{Type: model.StreamPartTypeToolCall, ID: id, ToolCallName: name, ToolCallInput: string(input)}
}

func skipReplyTestStep(parts ...model.StreamPart) model.StreamResponse {
	return residentPartsStream(append(parts, model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls})...)
}

func assertSkipReplyTestComplete(t *testing.T, s *Service, j job, language *capturedPromptModel, calls int, wantTranscript []string) {
	t.Helper()
	finished, err := s.DB.Run.Get(t.Context(), j.turn)
	if err != nil || finished.State != run.StateCompleted || finished.Error != "" {
		t.Fatalf("turn did not complete normally: %v, %v", finished, err)
	}
	if len(language.calls) != calls {
		t.Fatalf("model requests = %d, want %d", len(language.calls), calls)
	}
	if got := transcript(t, s, j.conversation); !slices.Equal(got, wantTranscript) {
		t.Fatalf("transcript = %v, want %v", got, wantTranscript)
	}
	if queueTest(t, s, j.conversation).Paused {
		t.Fatal("explicit silence paused the queue")
	}
}

func TestResidentSkipReplyCompletesSilently(t *testing.T) {
	for _, test := range []struct {
		name, platform string
		restart        bool
	}{
		{name: "web", platform: "web"},
		{name: "web after restart", platform: "web", restart: true},
		{name: "telegram", platform: "telegram"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, chat := newSkipReplyCase(t)
			inputRole := submitSkipReplyTestInput(t, s, chat, test.platform, noReplyTestMessage)
			j := nextJob(t, s, chat)
			language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if step != 1 || !promptTool(call, skipReplyTestTool) {
					t.Fatalf("skip tool unavailable on step %d or unexpected continuation", step)
				}
				header := skipReplyTestHeader(t, call, noReplyTestMessage)
				return skipReplyTestStep(
					model.StreamPart{Type: model.StreamPartTypeTextStart, ID: "text"},
					model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "text", Delta: "I should leave this message unanswered."},
					model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "text"},
					skipReplyTestCall(t, "skip", skipReplyTestTool, map[string]string{"message_id": header.id}),
				), nil
			}}
			s.Model = language
			if test.restart {
				interrupted, cancel := context.WithCancel(t.Context())
				defer cancel()
				stream := func(ctx context.Context, j job, state *checkpoint, lm model.LanguageModel) error {
					if err := s.Clara.stream(ctx, j, state, lm); err != nil {
						return err
					}
					cancel()
					return ctx.Err()
				}
				if err := s.execute(interrupted, j, stream, s.Clara.checkReply); !errors.Is(err, context.Canceled) {
					t.Fatalf("stop before settling turn: %v", err)
				}
				row, err := s.DB.Run.Get(t.Context(), j.turn)
				if err != nil || row.State != run.StateRunning {
					t.Fatalf("expected an unsettled turn before recovery: %v, %v", row, err)
				}
				state, err := readRunCheckpoint(t.Context(), s.DB.Client, chat, row.Checkpoint)
				if err != nil || !state.Complete || state.Final != "" {
					t.Fatalf("skip completion was not checkpointed: %+v, %v", state, err)
				}
			}
			if err := s.execute(t.Context(), j, s.Clara.stream, s.Clara.checkReply); err != nil {
				t.Fatal(err)
			}
			assertSkipReplyTestComplete(t, s, j, language, 1, []string{inputRole + ":" + noReplyTestMessage})
			countTest(t, 0, s.DB.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(j.turn)))
		})
	}
}

func TestResidentSkipReplyRejectedOnceReplyIsAccepted(t *testing.T) {
	for _, platform := range []string{"web", "telegram"} {
		t.Run(platform, func(t *testing.T) {
			s, chat := newSkipReplyCase(t)
			const text = "Send a visible reply."
			inputRole := submitSkipReplyTestInput(t, s, chat, platform, text)
			wantStatus := "delivered"
			if platform == "telegram" {
				wantStatus = "pending"
			}
			j := nextJob(t, s, chat)
			language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					if !promptTool(call, skipReplyTestTool) {
						t.Fatal("skip tool unavailable before choosing whether to reply")
					}
					header := skipReplyTestHeader(t, call, text)
					return skipReplyTestStep(skipReplyTestCall(t, "send", "message_send", SendOutput{Channel: header.channel, Text: "Visible reply."})), nil
				case 2:
					if !promptTool(call, skipReplyTestTool) || !promptTool(call, "message_send") {
						t.Fatal("unexpected tools after Agent replied")
					}
					result, ok := questionTestResults(call)["send"].(model.ToolResultOutputContentText)
					var receipt SentMessage
					if !ok || json.Unmarshal([]byte(result.Text), &receipt) != nil || receipt.Status != wantStatus {
						t.Fatalf("send receipt = %+v, want status %q", result, wantStatus)
					}
					header := skipReplyTestHeader(t, call, text)
					return skipReplyTestStep(skipReplyTestCall(t, "late", skipReplyTestTool, map[string]string{"message_id": header.id})), nil
				case 3:
					if _, ok := questionTestResults(call)["late"].(model.ToolResultOutputContentError); !ok {
						t.Fatal("skip_reply succeeded after a visible reply")
					}
					return residentTextStream(""), nil
				default:
					return nil, fmt.Errorf("unexpected model step %d after the reply", step)
				}
			}}
			s.Model = language
			if err := s.execute(t.Context(), j, s.Clara.stream, s.Clara.checkReply); err != nil {
				t.Fatal(err)
			}
			assertSkipReplyTestComplete(t, s, j, language, 3, []string{inputRole + ":" + text, "assistant:Visible reply."})
		})
	}
}

func TestResidentSkipReplyFollowsConsumedSteering(t *testing.T) {
	s, chat := newSkipReplyCase(t)
	const firstText = "Reply to the earlier message."
	submitTest(t, s, chat, firstText, "steer")
	j := nextJob(t, s, chat)
	language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if !promptTool(call, skipReplyTestTool) {
			t.Fatalf("skip tool unavailable for an unanswered input at step %d", step)
		}
		switch step {
		case 1:
			second := submitTest(t, s, chat, noReplyTestMessage, "steer")
			if second.TurnID != j.turn {
				t.Fatalf("steering attached to %q, want %q", second.TurnID, j.turn)
			}
			return skipReplyTestStep(skipReplyTestCall(t, "first-send", "message_send", SendOutput{Channel: "web", Text: "Earlier reply."})), nil
		case 2:
			skipReplyTestHeader(t, call, noReplyTestMessage)
			first := skipReplyTestHeader(t, call, firstText)
			return skipReplyTestStep(skipReplyTestCall(t, "stale-skip", skipReplyTestTool, map[string]string{"message_id": first.id})), nil
		case 3:
			if _, ok := questionTestResults(call)["stale-skip"].(model.ToolResultOutputContentError); !ok {
				t.Fatal("skipping a stale message was not rejected")
			}
			second := skipReplyTestHeader(t, call, noReplyTestMessage)
			return skipReplyTestStep(skipReplyTestCall(t, "current-skip", skipReplyTestTool, map[string]string{"message_id": second.id})), nil
		default:
			return nil, fmt.Errorf("unexpected model step %d after skipping the steered input", step)
		}
	}}
	s.Model = language
	if err := s.execute(t.Context(), j, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	// The earlier reply was persisted after the steering message was received.
	assertSkipReplyTestComplete(t, s, j, language, 3, []string{"user:" + firstText, "user:" + noReplyTestMessage, "assistant:Earlier reply."})
}

func TestResidentSkipReplyRejectsMessageFromAnotherConversation(t *testing.T) {
	s, chat := newSkipReplyCase(t)
	other := ordinaryTest(t, s)
	foreign := submitTest(t, s, other.ID, "Unrelated message", "steer")
	row, err := s.DB.Message.Query().Where(message.KeyEQ(foreign.MessageID)).Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat, noReplyTestMessage, "steer")
	j := nextJob(t, s, chat)
	language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return skipReplyTestStep(skipReplyTestCall(t, "foreign-skip", skipReplyTestTool, map[string]string{"message_id": messageReference(row)})), nil
		case 2:
			if _, ok := questionTestResults(call)["foreign-skip"].(model.ToolResultOutputContentError); !ok {
				t.Fatal("skipping a message from another conversation was not rejected")
			}
			header := skipReplyTestHeader(t, call, noReplyTestMessage)
			return skipReplyTestStep(skipReplyTestCall(t, "local-skip", skipReplyTestTool, map[string]string{"message_id": header.id})), nil
		default:
			return nil, fmt.Errorf("unexpected model step %d after skipping the local message", step)
		}
	}}
	s.Model = language
	if err := s.execute(t.Context(), j, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	assertSkipReplyTestComplete(t, s, j, language, 2, []string{"user:" + noReplyTestMessage})
}

func TestResidentSkipReplyRejectsConflictingSendBeforeDelivery(t *testing.T) {
	for _, skipFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("skip-first=%v", skipFirst), func(t *testing.T) {
			s, chat := newSkipReplyCase(t)
			submitTest(t, s, chat, noReplyTestMessage, "steer")
			j := nextJob(t, s, chat)
			language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				header := skipReplyTestHeader(t, call, noReplyTestMessage)
				args := map[string]string{"message_id": header.id}
				switch step {
				case 1:
					parts := []model.StreamPart{
						skipReplyTestCall(t, "conflicting-send", "message_send", SendOutput{Channel: "web", Text: "Do not send this."}),
						skipReplyTestCall(t, "conflicting-skip", skipReplyTestTool, args),
					}
					if skipFirst {
						slices.Reverse(parts)
					}
					return skipReplyTestStep(parts...), nil
				case 2:
					results := questionTestResults(call)
					for _, id := range []string{"conflicting-send", "conflicting-skip"} {
						if _, ok := results[id].(model.ToolResultOutputContentError); !ok {
							t.Fatalf("conflicting call %s was not rejected: %+v", id, results[id])
						}
					}
					return skipReplyTestStep(skipReplyTestCall(t, "skip-alone", skipReplyTestTool, args)), nil
				default:
					return nil, fmt.Errorf("unexpected model step %d after skipping without conflict", step)
				}
			}}
			s.Model = language
			if err := s.execute(t.Context(), j, s.Clara.stream, s.Clara.checkReply); err != nil {
				t.Fatal(err)
			}
			assertSkipReplyTestComplete(t, s, j, language, 2, []string{"user:" + noReplyTestMessage})
		})
	}
}
