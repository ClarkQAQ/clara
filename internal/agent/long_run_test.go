package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"clara/ent/cloud/run"
	"clara/pkg/model"
)

type longRunFixture struct {
	Demo
	cancel    context.CancelFunc
	steps     int
	summaries int
}

func (m *longRunFixture) ModelLimits() (int64, int64, []string) {
	return 44_000, 100, []string{"text"}
}

func (m *longRunFixture) Generate(context.Context, model.Call) (*model.Response, error) {
	m.summaries++
	return demoText("Saved task progress."), nil
}

func (m *longRunFixture) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	if !strings.Contains(promptLayerText(call, model.MessageRoleUser), "long task original request") {
		return nil, errors.New("original request was lost")
	}
	if m.cancel != nil && m.summaries > 0 {
		m.cancel()
		return nil, ctx.Err()
	}
	m.steps++
	if m.steps == 105 {
		return residentTextStream("Long task complete."), nil
	}
	command := "true"
	if m.summaries == 0 {
		// Leave room for two compactions even with only the six direct tools.
		command = "printf " + strings.Repeat("a", 2048)
	}
	if m.steps == 1 {
		command = "printf once >> long-task-probe.txt"
	}
	input, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		return nil, err
	}
	return residentPartsStream(
		model.StreamPart{
			Type: model.StreamPartTypeToolCall, ID: fmt.Sprintf("long-%d", m.steps),
			ToolCallName: "bash", ToolCallInput: string(input),
		},
		model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
	), nil
}

func TestLongRunCompactsAndResumes(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat, err := s.Create(ctx, "one", "Long run fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	input := submitTest(t, s, chat.ID, "long task original request", "steer")
	j := nextJob(t, s, chat.ID)
	worker, cancel := context.WithCancel(ctx)
	defer cancel()
	first := &longRunFixture{cancel: cancel}
	s.Model = first
	if err := s.run(worker, j); !errors.Is(err, context.Canceled) || first.summaries != 1 {
		t.Fatalf("first worker stopped after %d steps and %d summaries: %v", first.steps, first.summaries, err)
	}
	before, err := s.DB.Run.Get(ctx, input.TurnID)
	if err != nil || before.State != run.StateRunning || !strings.Contains(string(before.Checkpoint), "Saved task progress.") {
		t.Fatalf("compacted checkpoint was not left resumable: %v", err)
	}

	restarted := &longRunFixture{steps: first.steps}
	s.Model = restarted
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	after, err := s.DB.Run.Get(ctx, input.TurnID)
	if err != nil || after.State != run.StateCompleted || restarted.steps != 105 || restarted.summaries < 1 {
		t.Fatalf("resumed after %d steps, reached %d steps and %d more summaries: %v", first.steps, restarted.steps, restarted.summaries, err)
	}
	data, err := s.Blobs.Read(ctx, "one", "/long-task-probe.txt")
	if err != nil || string(data) != "once" {
		t.Fatalf("first tool effect was skipped or repeated: %q, %v", data, err)
	}
}
