package execution_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	"clara/internal/apperror"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/retry"
	"clara/internal/selected/chat/cloud/roles"
	"clara/internal/selected/chat/cloud/titles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/models/cloud"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

type retryStopModel struct {
	demo.Fixture
	calls atomic.Int32
}

func (m *retryStopModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	m.calls.Add(1)
	return func(yield func(model.StreamPart) bool) {
		if yield(model.StreamPart{Type: model.StreamPartTypeTextDelta, Delta: "draft"}) {
			yield(model.StreamPart{Type: model.StreamPartTypeError, Error: &model.ProviderError{
				StatusCode: 502, ResponseHeaders: map[string]string{"retry-after": "30"},
			}})
		}
	}, nil
}

func TestStopCloudModelDuringRetryDelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := agenttest.New(t)
	language := &retryStopModel{}
	s.Model = language
	chat, err := s.Conversations.Create(ctx, "one", "Stop retry", false)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Conversations.Send(ctx, "one", chat.ID, "Stop during backoff.", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	changes, unsubscribe := s.DB.WatchTimeline(chat.ID)
	defer unsubscribe()
	t.Cleanup(s.Background.Wait)
	if err := s.Workers.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor := func(check func() bool) {
		t.Helper()
		for !check() {
			select {
			case <-changes:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	waitFor(func() bool {
		retrying, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ(retry.ModelRetryEvent)).Exist(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return retrying
	})
	if err := s.Conversations.Stop(ctx, "one", chat.ID, false, turn); err != nil {
		t.Fatal(err)
	}
	waitFor(func() bool {
		current, err := s.DB.Run.Get(ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		return current.State == run.StateStopped
	})
	if calls := language.calls.Load(); calls != 1 {
		t.Fatalf("model requests after stopping = %d", calls)
	}
	agenttest.CountTest(t, 0, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ(retry.ModelRetryEvent)))
}

func TestAgentTickSettlementRefreshesForegroundContinuation(t *testing.T) {
	s, chat, at := agenttest.TestAgentTickOwner(t)
	ctx := t.Context()
	input := agenttest.SubmitTest(t, s, chat.ID, "Foreground request.", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, j)
	state.ModelReplayable = new(true)
	agenttest.FinishContinueFixture(t, s, j, state)
	_, failedAt := agenttest.ContinueTestTarget(t, s, chat)

	tickAt := at + s.Limits().TickInterval.Milliseconds()
	claim := agenttest.RequireTickClaim(t, s, "tick-before-continue", tickAt)
	if turn, _ := agenttest.ContinueTestTarget(t, s, chat); turn != "" {
		t.Fatalf("foreground continuation offered during heartbeat for %q", turn)
	}
	refresh := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.TurnIDEQ(""), event.KindEQ("state"))
	agenttest.CountTest(t, 1, refresh.Clone())
	if err := s.Ticks.FinishAgentTick(ctx, claim, turnstate.TickResidentResult{}, nil, tickAt+1); err != nil {
		t.Fatal(err)
	}
	if turn, sequence := agenttest.ContinueTestTarget(t, s, chat); turn != input.TurnID || sequence != failedAt || failedAt <= 0 {
		t.Fatalf("continuation after heartbeat = %q/%d", turn, sequence)
	}
	agenttest.CountTest(t, 2, refresh)
}

func TestApprovedPlanSurvivesModelContinuation(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	planID := agenttest.SaveTestProposal(t, s, chat.ID, "# Continue")
	turn, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, planID, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, j)
	state.ModelReplayable = new(true)
	agenttest.FinishContinueFixture(t, s, j, state)
	failedTurn, sequence := agenttest.ContinueTestTarget(t, s, chat)
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, failedTurn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	resumed := agenttest.NextJob(t, s, chat.ID)
	if resumed.Turn != turn || resumed.PlanID != planID || resumed.Plan {
		t.Fatalf("unexpected resumed job: %+v", resumed)
	}
	plan, err := s.DB.ConversationPlan.Get(ctx, planID)
	if err != nil || plan.State != checkpoint.PlanRunning || plan.TurnID != turn {
		t.Fatalf("resumed plan = %+v, %v", plan, err)
	}
}

func TestCloudModelStepRetriesAndContinuesThroughRelay(t *testing.T) {
	for _, interruptions := range []int{1, retry.Limit + 1} {
		t.Run(fmt.Sprint(interruptions), func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			var requests, toolCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Retry-After-Ms", "1")
				step := int(requests.Add(1))
				if step == 1 {
					args := host.PromptJSON(map[string]string{"code": "return await tools.count_fixture({})"})
					fmt.Fprintf(w, "data: "+`{"id":"cmpl_tool","model":"fixture","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_fixture","type":"function","function":{"name":"codemode","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", args)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || strings.Count(string(body), "fixture result") != 1 {
					t.Errorf("request %d lost or duplicated the checkpointed tool result: %v", step, err)
				}
				if step <= interruptions+1 {
					fmt.Fprintf(w, "data: "+`{"id":"cmpl_draft","model":"fixture","choices":[{"index":0,"delta":{"content":"draft %d"}}]}`+"\n\n", step)
					return
				}
				fmt.Fprint(w, "data: "+`{"id":"cmpl_reply","model":"fixture","choices":[{"index":0,"delta":{"content":"verified answer"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(upstream.Close)
			agenttest.UseTestModelRelay(t, s, upstream.URL, "completions")

			chat, err := s.Conversations.Create(ctx, "one", "Retry test", false)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := s.Conversations.Send(ctx, "one", chat.ID, "Check the fixture.", "", "", "user")
			if err != nil {
				t.Fatal(err)
			}
			effect := tool.Func(tool.Definition{Name: "count_fixture", Description: "Record a test effect.", Effects: []tool.Effect{tool.EffectWrite}},
				func(context.Context, struct{}) (tool.Result, error) {
					toolCalls.Add(1)
					return tool.TextResult("fixture result"), nil
				})
			execute := func() {
				t.Helper()
				err := s.Execution.Execute(ctx, agenttest.NextJob(t, s, chat.ID), func(ctx context.Context, j turnstate.Job, state *checkpoint.State, language model.LanguageModel) error {
					return s.Execution.StreamModel(ctx, j, state, language, []tool.Tool{effect}, func() string { return j.Cwd }, roles.CodingRole)
				}, nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			execute()

			if interruptions > retry.Limit {
				current, err := s.DB.Run.Get(ctx, turn)
				if err != nil || current.State != run.StateFailed {
					t.Fatalf("exhausted turn = %v, %v", current, err)
				}
				_, failure := apperror.Decode(current.Error)
				if failure.Reason != "upstream_stream_interrupted" || failure.UpstreamHTTPStatus != http.StatusBadGateway {
					t.Fatalf("exhausted error = %+v", failure)
				}
				draft, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ(retry.ModelPartialEvent)).Only(ctx)
				if err != nil || draft.Body != fmt.Sprintf("draft %d", interruptions+1) {
					t.Fatalf("failed preview = %v, %v", draft, err)
				}
				var id string
				var sequence int64
				if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
					var err error
					id, sequence, err = chats.ContinueTarget(ctx, tx, chat)
					return err
				}); err != nil || id != turn || sequence == 0 {
					t.Fatalf("continuation target = %q, %d, %v", id, sequence, err)
				}
				if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
					t.Fatal(err)
				}
				execute()
				agenttest.AssertModelCallLogs(t, s, 1, interruptions, 1)
			} else {
				agenttest.AssertModelCallLogs(t, s, 1, interruptions+1)
			}

			current, err := s.DB.Run.Get(ctx, turn)
			if err != nil || current.State != run.StateCompleted || current.Error != "" {
				t.Fatalf("recovered turn = %v, %v", current, err)
			}
			if got := agenttest.Transcript(t, s, chat.ID); !slices.Equal(got, []string{"user:Check the fixture.", "assistant:verified answer"}) {
				t.Fatalf("recovered transcript = %v", got)
			}
			if toolCalls.Load() != 1 || int(requests.Load()) != interruptions+2 {
				t.Fatalf("tool calls = %d, requests = %d", toolCalls.Load(), requests.Load())
			}
			// One script result and one nested tool result survive all model retries.
			agenttest.CountTest(t, 2, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("tool.result")))
			agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ(checkpoint.ToolBoundaryEvent)))
		})
	}
}

func TestCompactionAndTitleRetryTiming(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := agenttest.New(t)
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := requests.Add(1)
		if step%2 == 1 {
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if step == 6 {
			fmt.Fprintf(w, `{"status":"completed","output":[{"type":"function_call","call_id":"call_title","name":%q,"arguments":%q}]}`, titles.ConversationTitleTool, `{"title":"Summary"}`)
			return
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Summary"}]}]}`)
	}))
	t.Cleanup(upstream.Close)
	agenttest.UseTestModelRelay(t, s, upstream.URL, "responses")
	language, err := s.LanguageModel(ctx, "one", "fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	history := []model.Message{model.NewUserMessage("First message")}
	if _, err := (prompting.Request{}).Prepare(ctx, language, history, prompt.Window{}, true); err != nil {
		t.Fatal(err)
	}
	chat := &ent.Conversation{AccountID: "one", ModelAlias: "fixture"}
	if _, err := s.Context.CompactHistory(ctx, chat, "", history); err != nil {
		t.Fatal(err)
	}
	if _, _, err := titles.GenerateConversationTitle(relay.WithConversationTitleRequest(ctx), language, "", "First message", "Reply"); err != nil {
		t.Fatal(err)
	}
	agenttest.AssertModelCallLogs(t, s, 2, 2, 2)
}

func TestManualCompactionExhaustsModelRetryLimit(t *testing.T) {
	s := agenttest.New(t)
	chat, original := agenttest.SeedManualContext(t, s, false)
	attempts := 0
	s.Model = &agenttest.CompactionModel{Summarize: func(context.Context, model.Call) (*model.Response, error) {
		attempts++
		return nil, &model.ProviderError{StatusCode: http.StatusTooManyRequests, ResponseHeaders: map[string]string{"retry-after-ms": "1"}}
	}}
	if err := s.Context.Compress(t.Context(), "one", chat.ID); err == nil || attempts != retry.Limit+1 {
		t.Fatalf("compaction attempts %d, err %v", attempts, err)
	}
	saved, err := chatlog.WorkingContext(t.Context(), s.DB.Client, chat.ID)
	if err != nil || !slices.Equal(saved.History, original) {
		t.Fatalf("exhausted summary retry changed history: %v", err)
	}
	for _, kind := range []string{retry.ModelRetryEvent, retry.ModelRetryEndEvent} {
		agenttest.CountTest(t, retry.Limit, s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(kind)))
	}
}
