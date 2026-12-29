package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"clara/pkg/model"
)

type outputFixture struct {
	mu       sync.Mutex
	contents map[string]string
}

func (s *outputFixture) Put(_ context.Context, text string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref := strconv.Itoa(len(s.contents))
	s.contents[ref] = text
	return ref, nil
}

func (s *outputFixture) Get(_ context.Context, ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.contents[ref], nil
}

type batchModel struct {
	model.LanguageModel
	ran bool
}

func (m *batchModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	if m.ran {
		return responseStream(&model.Response{FinishReason: model.FinishReasonStop, Content: model.ResponseContent{model.TextContent{Text: "done"}}}), nil
	}
	m.ran = true
	response := &model.Response{FinishReason: model.FinishReasonToolCalls}
	for i := range 129 {
		name := "read"
		if i%3 == 2 {
			name = "write"
		}
		response.Content = append(response.Content, model.ToolCallContent{ToolCallID: strconv.Itoa(i), ToolName: name, Input: "{}"})
	}
	return responseStream(response), nil
}

type executionFixture struct {
	model.AgentTool
	effect  model.Effect
	timeout time.Duration
	wait    bool
}

func (f executionFixture) Info() model.ToolInfo {
	i := f.AgentTool.Info()
	i.Effect = f.effect
	i.Parallel = f.effect == model.EffectRead
	i.Timeout = f.timeout
	i.TaskWait = f.wait
	return i
}

func TestMixedToolBatchRetainsOrderAndCompleteResults(t *testing.T) {
	store := &outputFixture{contents: map[string]string{}}
	ctx := WithToolLimits(t.Context(), ToolLimits{Parallel: 2, OutputBytes: 512 << 10, Store: store})
	var mu sync.Mutex
	var calls [129]bool
	body := strings.Repeat("界", (512<<10)/3) + "ok"
	run := func(_ context.Context, _ struct{}, call model.ToolCall) (model.ToolResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		i, err := strconv.Atoi(call.ID)
		if err != nil || calls[i] {
			return model.ToolResponse{}, fmt.Errorf("duplicate or invalid id %q", call.ID)
		}
		if i >= 3 && !calls[(i/3)*3-1] || i%3 == 2 && (!calls[i-2] || !calls[i-1]) {
			return model.ToolResponse{}, fmt.Errorf("broken dependency at %d", i)
		}
		calls[i] = true
		result := model.NewTextResponse(body)
		result.Paged = i%2 == 0
		return result, nil
	}
	inspect := executionFixture{AgentTool: model.NewAgentTool("read", "Inspect", run), effect: model.EffectRead}
	record := executionFixture{AgentTool: model.NewAgentTool("write", "Record", run), effect: model.EffectWrite}
	engine := NewAgent(&batchModel{}, WithTools(inspect, record))
	count := 0
	result, err := engine.Stream(ctx, AgentStreamCall{Prompt: "Check all", OnToolResult: func(r model.ToolResultContent) error {
		v, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](r.Result)
		if r.ToolCallID != strconv.Itoa(count) || !ok || !strings.Contains(v.Text, "read") || !utf8.ValidString(v.Text) {
			return fmt.Errorf("unexpected result %d (%s)", count, r.ToolCallID)
		}
		count++
		return nil
	}})
	if err != nil || count != 129 || len(store.contents) != 129 {
		t.Fatalf("results %d, stored %d: %v", count, len(store.contents), err)
	}
	for ref, text := range store.contents {
		if text != body {
			t.Fatalf("incomplete output %s", ref)
		}
	}
	data, err := json.Marshal(result.Steps[0].Messages)
	if err != nil || len(data) >= 2*ToolLimitsFrom(ctx).OutputBytes || strings.Count(string(data), "Continue with read") != 129 {
		t.Fatalf("checkpoint %d bytes: %v", len(data), err)
	}
}

func TestToolDeadlinesHonorLongCommandsAndTaskWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := WithToolLimits(t.Context(), ToolLimits{Timeout: 10 * time.Minute, TaskWait: 35 * time.Minute})
		for _, tc := range []struct {
			declared, want time.Duration
			wait           bool
		}{
			{0, 10 * time.Minute, false}, {31 * time.Minute, 31 * time.Minute, false}, {0, 35 * time.Minute, true},
		} {
			run := model.NewAgentTool("inspect", "Inspect", func(ctx context.Context, _ struct{}, _ model.ToolCall) (model.ToolResponse, error) {
				start := time.Now()
				<-ctx.Done()
				if elapsed := time.Since(start); elapsed != tc.want {
					t.Errorf("elapsed %v, expected %v", elapsed, tc.want)
				}
				return model.ToolResponse{}, ctx.Err()
			})
			item := executionFixture{AgentTool: run, timeout: tc.declared, wait: tc.wait}
			new(agent).dispatchTool(ctx, map[string]AgentTool{"inspect": item}, model.ToolCallContent{ToolName: "inspect", Input: "{}"}, nil, nil)
		}
	})
}

type unavailableOutputStore struct{ OutputStore }

func (unavailableOutputStore) Put(context.Context, string) (string, error) {
	return "", fmt.Errorf("disk full")
}

func TestAgentPreservesStatusWhenOutputSaveFails(t *testing.T) {
	ctx := WithToolLimits(t.Context(), ToolLimits{OutputBytes: 18, Store: unavailableOutputStore{}})
	calls := 0
	item := model.NewAgentTool("inspect", "Inspect", func(context.Context, struct{}, model.ToolCall) (model.ToolResponse, error) {
		calls++
		return model.ToolResponse{Type: "text", Content: "exit_code: 1\n" + strings.Repeat("查", 30), Metadata: "retained", StopTurn: true}, nil
	})
	result := new(agent).dispatchTool(ctx, map[string]AgentTool{"inspect": item}, model.ToolCallContent{ToolName: "inspect", Input: "{}"}, nil, nil)
	failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Result)
	if !ok || !result.StopTurn || result.ClientMetadata != "retained" || calls != 1 {
		t.Fatalf("unexpected result: %+v, calls=%d", result, calls)
	}
	text := failure.Error.Error()
	if !strings.HasPrefix(text, "exit_code: 1\n查\n") || !strings.Contains(text, "disk full") || !utf8.ValidString(text) || strings.Contains(text, "read") {
		t.Fatalf("missing status or invalid continuation: %q", text)
	}
	if result.OriginalOutput.SaveError != "disk full" || result.OriginalOutput.Ref != "" {
		t.Fatalf("lost output failure: %+v", result.OriginalOutput)
	}
}

func TestOriginalOutputSurvivesBatchPaging(t *testing.T) {
	store := &outputFixture{contents: map[string]string{}}
	ctx := WithToolLimits(t.Context(), ToolLimits{OutputBytes: 64, Store: store}.forBatch(2))
	text := strings.Repeat("检查", 1024)
	item := model.NewAgentTool("inspect", "Inspect", func(ctx context.Context, _ struct{}, _ model.ToolCall) (model.ToolResponse, error) {
		return PageToolResult(ctx, model.NewTextResponse(text)), nil
	})
	var raw ToolResponse
	got := new(agent).dispatchTool(ctx, map[string]AgentTool{"inspect": item}, model.ToolCallContent{ToolName: "inspect", Input: "{}"}, nil, &raw)
	if len(store.contents) != 2 || store.contents[got.OriginalOutput.Ref] != text || got.OriginalOutput.Bytes != int64(len(text)) || raw.OriginalOutput != got.OriginalOutput {
		t.Fatalf("lost the first of %d output pages: %+v", len(store.contents), got.OriginalOutput)
	}
	if !strings.Contains(raw.Content, "read") || strings.Contains(raw.Content, text) {
		t.Fatal("script result should still contain only the requested page")
	}
	for _, v := range []any{raw, got} {
		body, err := json.Marshal(v)
		if err != nil || strings.Contains(string(body), "OriginalOutput") || strings.Contains(string(body), text) {
			t.Fatalf("unexpected serialized output %s: %v", body, err)
		}
	}
}

func TestBatchUsesConfiguredPageSizeAndKeepsReadOutputCursor(t *testing.T) {
	store := &outputFixture{contents: map[string]string{}}
	limits := ToolLimits{OutputBytes: 32 << 20, Store: store}.forBatch(2)
	if limits.OutputBytes != 16<<20 {
		t.Fatalf("unexpected page size: %d", limits.OutputBytes)
	}
	ctx := WithToolLimits(t.Context(), ToolLimits{OutputBytes: 8, Store: store}.forBatch(2))
	page, err := OutputPage("界界界", "first", 0, ToolLimitsFrom(ctx).OutputBytes)
	if err != nil {
		t.Fatal(err)
	}
	item := model.NewAgentTool("read", "Read", func(context.Context, struct{}, model.ToolCall) (ToolResponse, error) {
		return ToolResponse{Content: page, Type: "text", Paged: true}, nil
	})
	got := new(agent).dispatchTool(ctx, map[string]AgentTool{"read": item}, model.ToolCallContent{ToolName: "read", Input: `{"ref":"first"}`}, nil, nil)
	body, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](got.Result)
	if !ok || body.Text != page || len(store.contents) != 0 {
		t.Fatal("a continuation was wrapped in a second continuation")
	}
}

func TestSessionPersistenceTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := WithToolLimits(t.Context(), ToolLimits{PersistTimeout: 2 * time.Minute})
		session, err := NewSession(ctx, NewAgent(&batchModel{}), NewMemoryStore())
		if err != nil {
			t.Fatal(err)
		}
		for _, test := range []struct{ override, want time.Duration }{
			{0, 2 * time.Minute}, {time.Second, time.Second}, {time.Hour, time.Hour},
		} {
			parent := WithToolLimits(t.Context(), ToolLimits{PersistTimeout: test.override})
			write, cancel := session.persistence(parent)
			start := time.Now()
			<-write.Done()
			cancel()
			if elapsed := time.Since(start); elapsed != test.want || parent.Err() != nil {
				t.Fatalf("persistence took %v, expected %v", elapsed, test.want)
			}
		}
	})
}

type routedDeadline struct{ model.AgentTool }

func (routedDeadline) CallTimeout(call model.ToolCall) time.Duration {
	if call.Input == `{"role":"external"}` {
		return 30 * time.Minute
	}
	return 0
}

func TestRoutedToolDeadline(t *testing.T) {
	for input, want := range map[string]time.Duration{`{}`: DefaultToolTimeout, `{"role":"external"}`: 30 * time.Minute} {
		observed := false
		item := model.NewAgentTool("route", "fixture", func(ctx context.Context, _ map[string]any, _ model.ToolCall) (model.ToolResponse, error) {
			observed = true
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > want || time.Until(deadline) < want-time.Second {
				t.Errorf("deadline for %s is %v, expected %v", input, time.Until(deadline), want)
			}
			return model.ToolResponse{}, nil
		})
		new(agent).dispatchTool(t.Context(), map[string]AgentTool{"route": routedDeadline{item}}, model.ToolCallContent{ToolName: "route", Input: input}, nil, nil)
		if !observed {
			t.Fatalf("route skipped for %s", input)
		}
	}
}
