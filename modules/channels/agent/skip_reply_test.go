package messaging_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
)

const skipReplyTestTool = "clara__message__skip_reply"

const noReplyTestMessage = "别回复这条消息!"

func submitSkipReplyTestInput(t *testing.T, s *agent.Service, chat, platform, text string) string {
	t.Helper()
	if platform == "web" {
		agenttest.SubmitTest(t, s, chat, text, "steer")
		return "user"
	}
	credential := []byte("fixture")
	if err := s.DB.ChannelBinding.Create().SetID("telegram").SetAccountID("one").SetPlatform("telegram").
		SetPeer("17").SetCredential(credential).SetCredentialHash("telegram").SetEnabled(true).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	metadata := &wire.InboundMetadata{NativeMessageID: "41"}
	if _, err := s.Conversations.SendChannel(t.Context(), "one", chat, text, "read-this", "telegram", "41", credential, nil, nil, metadata); err != nil {
		t.Fatal(err)
	}
	return "channel"
}

func skipReplyTestHeader(t *testing.T, call model.Call, text string) chatlog.MessageHeader {
	t.Helper()
	for _, item := range call.Prompt {
		header, body, ok := chatlog.ModelInputHeader(item)
		if ok && header.ID != "" && body == text {
			return header
		}
	}
	t.Fatalf("model did not receive the message %q", text)
	return chatlog.MessageHeader{}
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
			s, chat := agenttest.NewSkipReplyCase(t)
			inputRole := submitSkipReplyTestInput(t, s, chat, test.platform, noReplyTestMessage)
			j := agenttest.NextJob(t, s, chat)
			language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if step != 1 || !agenttest.PromptTool(call, skipReplyTestTool) {
					t.Fatalf("skip tool unavailable on step %d or unexpected continuation", step)
				}
				header := skipReplyTestHeader(t, call, noReplyTestMessage)
				return agenttest.SkipReplyTestStep(
					model.StreamPart{Type: model.StreamPartTypeTextStart, ID: "text"},
					model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "text", Delta: "I should leave this message unanswered."},
					model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "text"},
					agenttest.SkipReplyTestCall(t, "skip", skipReplyTestTool, map[string]string{"message_id": header.ID}),
				), nil
			}}
			s.Model = language
			if test.restart {
				interrupted, cancel := context.WithCancel(t.Context())
				defer cancel()
				stream := func(ctx context.Context, j turnstate.Job, state *checkpoint.State, lm model.LanguageModel) error {
					if err := s.Execution.StreamResident(ctx, j, state, lm); err != nil {
						return err
					}
					cancel()
					return ctx.Err()
				}
				if err := s.Execution.Execute(interrupted, j, stream, s.Execution.CheckReply); !errors.Is(err, context.Canceled) {
					t.Fatalf("stop before settling turn: %v", err)
				}
				row, err := s.DB.Run.Get(t.Context(), j.Turn)
				if err != nil || row.State != run.StateRunning {
					t.Fatalf("expected an unsettled turn before recovery: %v, %v", row, err)
				}
				state, err := checkpoint.ReadRunCheckpoint(t.Context(), s.DB.Client, chat, row.Checkpoint)
				if err != nil || !state.Complete || state.Final != "" {
					t.Fatalf("skip completion was not checkpointed: %+v, %v", state, err)
				}
			}
			if err := s.Execution.Execute(t.Context(), j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
				t.Fatal(err)
			}
			agenttest.AssertSkipReplyTestComplete(t, s, j, language, 1, []string{inputRole + ":" + noReplyTestMessage})
			agenttest.CountTest(t, 0, s.DB.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(j.Turn)))
		})
	}
}

func TestResidentSkipReplyRejectedOnceReplyIsAccepted(t *testing.T) {
	for _, platform := range []string{"web", "telegram"} {
		t.Run(platform, func(t *testing.T) {
			s, chat := agenttest.NewSkipReplyCase(t)
			const text = "Send a visible reply."
			inputRole := submitSkipReplyTestInput(t, s, chat, platform, text)
			wantStatus := "delivered"
			if platform == "telegram" {
				wantStatus = "pending"
			}
			j := agenttest.NextJob(t, s, chat)
			language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					if !agenttest.PromptTool(call, skipReplyTestTool) {
						t.Fatal("skip tool unavailable before choosing whether to reply")
					}
					header := skipReplyTestHeader(t, call, text)
					return agenttest.SkipReplyTestStep(agenttest.SkipReplyTestCall(t, "send", "clara__message__send", chatlog.SendOutput{Channel: header.Channel, Text: "Visible reply."})), nil
				case 2:
					if !agenttest.PromptTool(call, skipReplyTestTool) || !agenttest.PromptTool(call, "clara__message__send") {
						t.Fatal("unexpected tools after Agent replied")
					}
					result, ok := agenttest.QuestionTestResults(call)["send"].(model.ToolResultOutputContentText)
					var receipt chatlog.SentMessage
					if !ok || json.Unmarshal([]byte(result.Text), &receipt) != nil || receipt.Status != wantStatus {
						t.Fatalf("send receipt = %+v, want status %q", result, wantStatus)
					}
					header := skipReplyTestHeader(t, call, text)
					return agenttest.SkipReplyTestStep(agenttest.SkipReplyTestCall(t, "late", skipReplyTestTool, map[string]string{"message_id": header.ID})), nil
				case 3:
					if _, ok := agenttest.QuestionTestResults(call)["late"].(model.ToolResultOutputContentError); !ok {
						t.Fatal("clara__message__skip_reply succeeded after a visible reply")
					}
					return agenttest.ResidentTextStream(""), nil
				default:
					return nil, fmt.Errorf("unexpected model step %d after the reply", step)
				}
			}}
			s.Model = language
			if err := s.Execution.Execute(t.Context(), j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
				t.Fatal(err)
			}
			agenttest.AssertSkipReplyTestComplete(t, s, j, language, 3, []string{inputRole + ":" + text, "assistant:Visible reply."})
		})
	}
}

func TestResidentSkipReplyFollowsConsumedSteering(t *testing.T) {
	s, chat := agenttest.NewSkipReplyCase(t)
	const firstText = "Reply to the earlier message."
	agenttest.SubmitTest(t, s, chat, firstText, "steer")
	j := agenttest.NextJob(t, s, chat)
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if !agenttest.PromptTool(call, skipReplyTestTool) {
			t.Fatalf("skip tool unavailable for an unanswered input at step %d", step)
		}
		switch step {
		case 1:
			second := agenttest.SubmitTest(t, s, chat, noReplyTestMessage, "steer")
			if second.TurnID != j.Turn {
				t.Fatalf("steering attached to %q, want %q", second.TurnID, j.Turn)
			}
			return agenttest.SkipReplyTestStep(agenttest.SkipReplyTestCall(t, "first-send", "clara__message__send", chatlog.SendOutput{Channel: "web", Text: "Earlier reply."})), nil
		case 2:
			skipReplyTestHeader(t, call, noReplyTestMessage)
			first := skipReplyTestHeader(t, call, firstText)
			return agenttest.SkipReplyTestStep(agenttest.SkipReplyTestCall(t, "stale-skip", skipReplyTestTool, map[string]string{"message_id": first.ID})), nil
		case 3:
			if _, ok := agenttest.QuestionTestResults(call)["stale-skip"].(model.ToolResultOutputContentError); !ok {
				t.Fatal("skipping a stale message was not rejected")
			}
			second := skipReplyTestHeader(t, call, noReplyTestMessage)
			return agenttest.SkipReplyTestStep(agenttest.SkipReplyTestCall(t, "current-skip", skipReplyTestTool, map[string]string{"message_id": second.ID})), nil
		default:
			return nil, fmt.Errorf("unexpected model step %d after skipping the steered input", step)
		}
	}}
	s.Model = language
	if err := s.Execution.Execute(t.Context(), j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	// The first send finishes before the next tool boundary consumes steering.
	agenttest.AssertSkipReplyTestComplete(t, s, j, language, 3, []string{"user:" + firstText, "assistant:Earlier reply.", "user:" + noReplyTestMessage})
}

func TestResidentSkipReplyRejectsMessageFromAnotherConversation(t *testing.T) {
	s, chat := agenttest.NewSkipReplyCase(t)
	other := agenttest.OrdinaryTest(t, s)
	foreign := agenttest.SubmitTest(t, s, other.ID, "Unrelated message", "steer")
	row, err := s.DB.Message.Query().Where(message.KeyEQ(foreign.MessageID)).Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat, noReplyTestMessage, "steer")
	j := agenttest.NextJob(t, s, chat)
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.SkipReplyTestStep(agenttest.SkipReplyTestCall(t, "foreign-skip", skipReplyTestTool, map[string]string{"message_id": chatlog.MessageReference(row)})), nil
		case 2:
			if _, ok := agenttest.QuestionTestResults(call)["foreign-skip"].(model.ToolResultOutputContentError); !ok {
				t.Fatal("skipping a message from another conversation was not rejected")
			}
			header := skipReplyTestHeader(t, call, noReplyTestMessage)
			return agenttest.SkipReplyTestStep(agenttest.SkipReplyTestCall(t, "local-skip", skipReplyTestTool, map[string]string{"message_id": header.ID})), nil
		default:
			return nil, fmt.Errorf("unexpected model step %d after skipping the local message", step)
		}
	}}
	s.Model = language
	if err := s.Execution.Execute(t.Context(), j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	agenttest.AssertSkipReplyTestComplete(t, s, j, language, 2, []string{"user:" + noReplyTestMessage})
}

func TestResidentSkipReplyRejectsConflictingSendBeforeDelivery(t *testing.T) {
	for _, skipFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("skip-first=%v", skipFirst), func(t *testing.T) {
			s, chat := agenttest.NewSkipReplyCase(t)
			agenttest.SubmitTest(t, s, chat, noReplyTestMessage, "steer")
			j := agenttest.NextJob(t, s, chat)
			language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				header := skipReplyTestHeader(t, call, noReplyTestMessage)
				args := map[string]string{"message_id": header.ID}
				switch step {
				case 1:
					parts := []model.StreamPart{
						agenttest.SkipReplyTestCall(t, "conflicting-send", "clara__message__send", chatlog.SendOutput{Channel: "web", Text: "Do not send this."}),
						agenttest.SkipReplyTestCall(t, "conflicting-skip", skipReplyTestTool, args),
					}
					if skipFirst {
						slices.Reverse(parts)
					}
					return agenttest.SkipReplyTestStep(parts...), nil
				case 2:
					results := agenttest.QuestionTestResults(call)
					for _, id := range []string{"conflicting-send", "conflicting-skip"} {
						if _, ok := results[id].(model.ToolResultOutputContentError); !ok {
							t.Fatalf("conflicting call %s was not rejected: %+v", id, results[id])
						}
					}
					return agenttest.SkipReplyTestStep(agenttest.SkipReplyTestCall(t, "skip-alone", skipReplyTestTool, args)), nil
				default:
					return nil, fmt.Errorf("unexpected model step %d after skipping without conflict", step)
				}
			}}
			s.Model = language
			if err := s.Execution.Execute(t.Context(), j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
				t.Fatal(err)
			}
			agenttest.AssertSkipReplyTestComplete(t, s, j, language, 2, []string{"user:" + noReplyTestMessage})
		})
	}
}
