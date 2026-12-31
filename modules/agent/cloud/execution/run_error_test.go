package execution_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"clara/ent/cloud/run"
	"clara/internal/apperror"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/model"
)

type runErrorModel struct{ demo.Fixture }

func (runErrorModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	return nil, &model.ProviderError{StatusCode: 429, Message: "fixture private provider detail",
		RequestBody: []byte("fixture private request"), ResponseHeaders: map[string]string{"retry-after-ms": "1"}}
}

func TestRunPersistsSafeFailureDetails(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	s.Model = runErrorModel{}
	chat, err := s.Conversations.Create(ctx, "one", "\u6267\u884c\u5931\u8d25", false)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Conversations.Send(ctx, "one", chat.ID, "\u6267\u884c", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	summary, detail := apperror.Decode(current.Error)
	if current.State != run.StateFailed || detail.Reason != "upstream_rate_limit" || detail.UpstreamHTTPStatus != 429 ||
		!strings.Contains(summary, turn) || strings.Contains(current.Error, "fixture private") {
		t.Fatalf("unexpected failure %s: %q", current.State, current.Error)
	}
}

func TestRunUnknownFailureOmitsInternalDetails(t *testing.T) {
	const turn, private = "turn-fixture", "private diagnostic details"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{err: errors.New(private), want: "run_failed"},
		{err: &host.CheckpointError{Cause: errors.New(private)}, want: "checkpoint_write_failed"},
	} {
		got := host.RunFailureDetail(turn, tc.err)
		summary, detail := apperror.Decode(got)
		if detail.Reason != tc.want || !strings.Contains(summary, turn) || strings.Contains(got, private) {
			t.Errorf("unexpected failure detail %q, want %q and run ID", got, tc.want)
		}
	}
}
