package agent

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
	"clara/ent/cloud/requestlog"
	"clara/ent/cloud/run"
	"clara/internal/apperror"
	"clara/internal/relay"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

type retryStopModel struct {
	Demo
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
	s := testService(t)
	language := &retryStopModel{}
	s.Model = language
	chat, err := s.Create(ctx, "one", "Stop retry", false)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Send(ctx, "one", chat.ID, "Stop during backoff.", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	changes, unsubscribe := s.DB.WatchTimeline(chat.ID)
	defer unsubscribe()
	t.Cleanup(s.workers.Wait)
	if err := s.dispatch(ctx); err != nil {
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
		retrying, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ(ModelRetryEvent)).Exist(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return retrying
	})
	if err := s.Stop(ctx, "one", chat.ID, false, turn); err != nil {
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
	countTest(t, 0, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ(ModelRetryEvent)))
}

func TestAgentTickSettlementRefreshesForegroundContinuation(t *testing.T) {
	s, chat, at := testAgentTickOwner(t)
	ctx := t.Context()
	input := submitTest(t, s, chat.ID, "Foreground request.", "steer")
	j := nextJob(t, s, chat.ID)
	state := startedContinueFixture(t, s, j)
	state.ModelReplayable = new(true)
	finishContinueFixture(t, s, j, state)
	_, failedAt := continueTestTarget(t, s, chat)

	tickAt := at + s.Limits().TickInterval.Milliseconds()
	claim := requireTickClaim(t, s, "tick-before-continue", tickAt)
	if turn, _ := continueTestTarget(t, s, chat); turn != "" {
		t.Fatalf("foreground continuation offered during heartbeat for %q", turn)
	}
	refresh := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.TurnIDEQ(""), event.KindEQ("state"))
	countTest(t, 1, refresh.Clone())
	if err := s.finishAgentTick(ctx, claim, tickResidentResult{}, nil, tickAt+1); err != nil {
		t.Fatal(err)
	}
	if turn, sequence := continueTestTarget(t, s, chat); turn != input.TurnID || sequence != failedAt || failedAt <= 0 {
		t.Fatalf("continuation after heartbeat = %q/%d", turn, sequence)
	}
	countTest(t, 2, refresh)
}

func TestApprovedPlanSurvivesModelContinuation(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	planID := saveTestProposal(t, s, chat.ID, "# Continue")
	turn, err := s.ApprovePlan(ctx, "one", chat.ID, planID, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, chat.ID)
	state := startedContinueFixture(t, s, j)
	state.ModelReplayable = new(true)
	finishContinueFixture(t, s, j, state)
	failedTurn, sequence := continueTestTarget(t, s, chat)
	if err := s.ContinueTurn(ctx, "one", chat.ID, failedTurn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	resumed := nextJob(t, s, chat.ID)
	if resumed.turn != turn || resumed.planID != planID || resumed.plan {
		t.Fatalf("unexpected resumed job: %+v", resumed)
	}
	plan, err := s.DB.ConversationPlan.Get(ctx, planID)
	if err != nil || plan.State != planRunning || plan.TurnID != turn {
		t.Fatalf("resumed plan = %+v, %v", plan, err)
	}
}

func TestCloudModelStepRetriesAndContinuesThroughRelay(t *testing.T) {
	for _, interruptions := range []int{1, modelRetryLimit + 1} {
		t.Run(fmt.Sprint(interruptions), func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			var requests, toolCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Retry-After-Ms", "1")
				step := int(requests.Add(1))
				if step == 1 {
					args := promptJSON(map[string]string{"code": "return await tools.count_fixture({})"})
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
			useTestModelRelay(t, s, upstream.URL, "completions")

			chat, err := s.Create(ctx, "one", "Retry test", false)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := s.Send(ctx, "one", chat.ID, "Check the fixture.", "", "", "user")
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
				err := s.execute(ctx, nextJob(t, s, chat.ID), func(ctx context.Context, j job, state *checkpoint, language model.LanguageModel) error {
					return s.streamModel(ctx, j, state, language, []tool.Tool{effect}, func() string { return j.cwd }, codingRole)
				}, nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			execute()

			if interruptions > modelRetryLimit {
				current, err := s.DB.Run.Get(ctx, turn)
				if err != nil || current.State != run.StateFailed {
					t.Fatalf("exhausted turn = %v, %v", current, err)
				}
				_, failure := apperror.Decode(current.Error)
				if failure.Reason != "upstream_stream_interrupted" || failure.UpstreamHTTPStatus != http.StatusBadGateway {
					t.Fatalf("exhausted error = %+v", failure)
				}
				draft, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ(ModelPartialEvent)).Only(ctx)
				if err != nil || draft.Body != fmt.Sprintf("draft %d", interruptions+1) {
					t.Fatalf("failed preview = %v, %v", draft, err)
				}
				var id string
				var sequence int64
				if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
					var err error
					id, sequence, err = ContinueTarget(ctx, tx, chat)
					return err
				}); err != nil || id != turn || sequence == 0 {
					t.Fatalf("continuation target = %q, %d, %v", id, sequence, err)
				}
				if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
					t.Fatal(err)
				}
				execute()
				assertModelCallLogs(t, s, 1, interruptions, 1)
			} else {
				assertModelCallLogs(t, s, 1, interruptions+1)
			}

			current, err := s.DB.Run.Get(ctx, turn)
			if err != nil || current.State != run.StateCompleted || current.Error != "" {
				t.Fatalf("recovered turn = %v, %v", current, err)
			}
			if got := transcript(t, s, chat.ID); !slices.Equal(got, []string{"user:Check the fixture.", "assistant:verified answer"}) {
				t.Fatalf("recovered transcript = %v", got)
			}
			if toolCalls.Load() != 1 || int(requests.Load()) != interruptions+2 {
				t.Fatalf("tool calls = %d, requests = %d", toolCalls.Load(), requests.Load())
			}
			// One script result and one nested tool result survive all model retries.
			countTest(t, 2, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("tool.result")))
			countTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ(ToolBoundaryEvent)))
		})
	}
}

func TestCompactionAndTitleRetryTiming(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := testService(t)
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
			fmt.Fprintf(w, `{"status":"completed","output":[{"type":"function_call","call_id":"call_title","name":%q,"arguments":%q}]}`, conversationTitleTool, `{"title":"Summary"}`)
			return
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Summary"}]}]}`)
	}))
	t.Cleanup(upstream.Close)
	useTestModelRelay(t, s, upstream.URL, "responses")
	language, err := s.languageModel(ctx, "one", "fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	history := []model.Message{model.NewUserMessage("First message")}
	if _, err := (requestPrompt{}).prepare(ctx, language, history, prompt.Window{}, true); err != nil {
		t.Fatal(err)
	}
	chat := &ent.Conversation{AccountID: "one", ModelAlias: "fixture"}
	if _, err := s.compactHistory(ctx, chat, "", history); err != nil {
		t.Fatal(err)
	}
	if _, _, err := generateConversationTitle(relay.WithConversationTitleRequest(ctx), language, "", "First message", "Reply"); err != nil {
		t.Fatal(err)
	}
	assertModelCallLogs(t, s, 2, 2, 2)
}

func TestManualCompactionExhaustsModelRetryLimit(t *testing.T) {
	s := testService(t)
	chat, original := seedManualContext(t, s, false)
	attempts := 0
	s.Model = &compactionModel{generate: func(context.Context, model.Call) (*model.Response, error) {
		attempts++
		return nil, &model.ProviderError{StatusCode: http.StatusTooManyRequests, ResponseHeaders: map[string]string{"retry-after-ms": "1"}}
	}}
	if err := s.Compress(t.Context(), "one", chat.ID); err == nil || attempts != modelRetryLimit+1 {
		t.Fatalf("compaction attempts %d, err %v", attempts, err)
	}
	saved, err := workingContext(t.Context(), s.DB.Client, chat.ID)
	if err != nil || !slices.Equal(saved.History, original) {
		t.Fatalf("exhausted summary retry changed history: %v", err)
	}
	for _, kind := range []string{ModelRetryEvent, ModelRetryEndEvent} {
		countTest(t, modelRetryLimit, s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(kind)))
	}
}

func assertModelCallLogs(t *testing.T, s *Service, requestsPerCall ...int) {
	t.Helper()
	rows := s.DB.RequestLog.Query().Where(requestlog.KindEQ("model")).Order(requestlog.ByID()).AllX(t.Context())
	for i, n := range requestsPerCall {
		if len(rows) < n {
			t.Fatalf("model call %d: got %d requests, want %d", i, len(rows), n)
		}
		var first, failed int64
		for j, row := range rows[:n] {
			if row.RetryStartedAt != first || row.PriorFailedMs != failed {
				t.Fatalf("model call %d request %d: first start %d, failed ms %d, want %d and %d", i, j, row.RetryStartedAt, row.PriorFailedMs, first, failed)
			}
			if j+1 < n {
				first = rows[0].CreatedAt
				failed += min(row.FinishedAt, rows[j+1].CreatedAt) - row.CreatedAt
			}
		}
		rows = rows[n:]
	}
	if len(rows) != 0 {
		t.Fatalf("got %d extra model requests", len(rows))
	}
}
