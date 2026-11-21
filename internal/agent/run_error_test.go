package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"clara-cloud/ent/run"
	"clara-code/pkg/model"
)

type runErrorModel struct{ Demo }

func (runErrorModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	return nil, &model.ProviderError{StatusCode: 429, Message: "fixture private provider detail", RequestBody: []byte("fixture private request")}
}

func TestRunPersistsSafeFailureDetails(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.Model = runErrorModel{}
	chat, err := s.Create(ctx, "one", "执行失败", false)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Send(ctx, "one", chat.ID, "执行", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != run.StateFailed || !strings.Contains(current.Error, "upstream_rate_limit · HTTP 429") ||
		!strings.Contains(current.Error, turn) || strings.Contains(current.Error, "fixture private") {
		t.Fatalf("unexpected failure %s: %q", current.State, current.Error)
	}
}

func TestRunUnknownFailureOmitsInternalDetails(t *testing.T) {
	const turn, private = "turn-fixture", "private diagnostic details"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{err: errors.New(private), want: "运行未完成"},
		{err: &checkpointError{cause: errors.New(private)}, want: "checkpoint_write_failed"},
		{err: &checkpointError{cause: errAgentContextLimit}, want: "agent_context_limit"},
	} {
		if got := runFailureDetail(turn, tc.err); !strings.Contains(got, tc.want) || !strings.Contains(got, turn) || strings.Contains(got, private) {
			t.Errorf("unexpected failure detail %q, want %q and run ID", got, tc.want)
		}
	}
}
