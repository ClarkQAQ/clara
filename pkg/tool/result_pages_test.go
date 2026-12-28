package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
)

type savedResults map[string]string

func (s savedResults) Put(_ context.Context, text string) (string, error) {
	ref := strconv.Itoa(len(s))
	s[ref] = text
	return ref, nil
}
func (s savedResults) Get(_ context.Context, ref string) (string, error) {
	v, ok := s[ref]
	if !ok {
		return "", errors.New("result not found")
	}
	return v, nil
}

func TestReadOutputReconstructsUTF8AcrossPageSizeChanges(t *testing.T) {
	text := strings.Repeat("中文😺", 120000) + "\n"
	store := savedResults{}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: store, OutputBytes: 65537})
	page, err := core.PageOutput(ctx, text)
	if err != nil {
		t.Fatal(err)
	}
	ctx = core.WithToolLimits(ctx, core.ToolLimits{Store: store, OutputBytes: 123457})
	read := ReadOutput()
	var body strings.Builder
	for {
		if !utf8.ValidString(page) {
			t.Fatal("invalid UTF-8")
		}
		part, marker, more := strings.Cut(page, "\n[bytes ")
		body.WriteString(part)
		if !more {
			break
		}
		_, cursor, ok := strings.Cut(marker, "read_output ")
		if !ok {
			t.Fatal("missing continuation")
		}
		result, err := read.Run(ctx, model.ToolCall{Input: strings.TrimSuffix(cursor, "]")})
		if err != nil || result.IsError || len(part) == 0 {
			t.Fatalf("page at %d: %v", body.Len(), err)
		}
		page = result.Content
	}
	if body.String() != text || len(store) != 1 {
		t.Fatalf("reconstructed %d of %d bytes, %d stored results", body.Len(), len(text), len(store))
	}
	invalid, err := read.Run(ctx, model.ToolCall{Input: `{"ref":"0","offset":1}`})
	if err != nil || !invalid.IsError {
		t.Fatal("accepted an offset inside a Unicode scalar")
	}
}

func TestLargeFileAndInstructionsAtPageBoundary(t *testing.T) {
	storage := memory.New()
	files := NewFiles(storage)
	files.InstructionsSource = func(context.Context, fs.Path) (string, error) { return "Follow the build rules.", nil }
	ctx := t.Context()
	for _, text := range []string{strings.Repeat("x", 512<<10), strings.Repeat("x", 512<<10-1) + "界" + strings.Repeat("y", 8<<20) + "尾\n"} {
		if _, err := storage.WriteFile(ctx, "/text", []byte(text), fs.WriteOptions{Overwrite: true}); err != nil {
			t.Fatal(err)
		}
		read := files.Read()
		var body strings.Builder
		for {
			result, err := read.Run(ctx, model.ToolCall{Input: fmt.Sprintf(`{"path":"/text","byte_offset":%d}`, body.Len())})
			if err != nil || result.IsError {
				t.Fatalf("read at byte %d: %v", body.Len(), err)
			}
			page, rules, ok := strings.Cut(result.Content, "\n\nApplicable project instructions:\n")
			if !ok || rules != "Follow the build rules." || !utf8.ValidString(page) {
				t.Fatal("missing instructions or broken character")
			}
			chunk, marker, more := strings.Cut(page, "\n[bytes ")
			if result.ScriptValue != chunk || !strings.Contains(result.ScriptDiagnostic, rules) {
				t.Fatal("incorrect script value or missing rules")
			}
			body.WriteString(chunk)
			if !more {
				break
			}
			if chunk == "" || !strings.Contains(marker, fmt.Sprintf("byte_offset=%d]", body.Len())) {
				t.Fatal(marker)
			}
		}
		if body.String() != text {
			t.Fatalf("read %d of %d bytes", body.Len(), len(text))
		}
	}
}

func TestSearchAndListResumeAfterSparseMatch(t *testing.T) {
	store := memory.New()
	for i := range 12 {
		name := fmt.Sprintf("/%02d.txt", i)
		if i >= 10 {
			name += ".go"
		}
		if _, err := store.WriteFile(t.Context(), fs.Path(name), []byte("needle\n"), fs.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	files := NewFiles(store)
	for _, tc := range []struct {
		item                Tool
		params, first, next string
	}{
		{files.List(), `"path":"/"`, "00.txt", "01.txt"},
		{files.Glob(), `"pattern":"*.go"`, "10.txt.go", "11.txt.go"},
		{files.Grep(), `"query":"needle","include":["*.go"]`, "10.txt.go", "11.txt.go"},
	} {
		for offset, want := range []string{tc.first, tc.next} {
			result, err := tc.item.Run(t.Context(), model.ToolCall{Input: fmt.Sprintf(`{%s,"limit":1,"offset":%d}`, tc.params, offset)})
			if err != nil || result.IsError || !strings.Contains(result.Content, want) || offset == 0 && !strings.Contains(result.Content, "offset=1") {
				t.Fatalf("%s: %s, %v", tc.item.Info().Name, result.Content, err)
			}
		}
	}
}

func TestTaskWaitContinuesExistingTaskAndPagesReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := savedResults{}
		ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: store, OutputBytes: 65536, TaskWait: 10 * time.Minute})
		report := strings.Repeat("报告", 100000) + "尾"
		manager := NewTaskManager(func(context.Context, TaskSpec, *TaskScope) (TaskSetup, error) {
			return TaskSetup{Model: runtimeFixture{reply: func(context.Context, model.Call) (string, error) {
				time.Sleep(11 * time.Minute)
				return report, nil
			}}}, nil
		}, 1, 1)
		scope := manager.Scope(ctx, "parent", ScopeOptions{})
		defer scope.Close(ctx)
		info, err := scope.Spawn(ctx, TaskSpec{Name: "worker", Role: "general", Message: "Read"})
		if err != nil {
			t.Fatal(err)
		}
		timed, err := waitTask(ctx, scope, info.ID, 0)
		if err != nil || !strings.Contains(timed.Content, info.ID) || !strings.Contains(timed.Content, "wait_agent") {
			t.Fatalf("no continuation: %v %s", err, timed.Content)
		}
		done, err := scope.Wait(ctx, info.ID, 0)
		if err != nil || done.Status != "completed" || !strings.Contains(done.Result, "read_output") || store["0"] != report {
			t.Fatalf("completion %s, %d bytes, %v", done.Status, len(done.Result), err)
		}
	})
}

func TestPersistentVerificationIncludesEarlyEvidenceAndEntireProposal(t *testing.T) {
	long := strings.Repeat("x", 70<<10)
	r := Runtime{State: &RuntimeState{Reports: "early report" + long}}
	history := []model.Message{model.NewUserMessage(long + "goal end"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolName: "read", Input: long + "input end"}}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{Output: model.ToolResultOutputContentText{Text: long + "output end"}}}}}
	brief := r.reviewBrief(history, long+"criteria end", long+"proposal end")
	for _, want := range []string{"goal end", "input end", "output end", "early report", "criteria end", "proposal end"} {
		if !strings.Contains(brief, want) {
			t.Fatalf("verification lost %q", want)
		}
	}
}

func TestChecklistCanAppendStep65(t *testing.T) {
	store := &MemoryPlan{}
	update := UpdatePlan(store)
	for _, tc := range []struct {
		count  int
		append bool
	}{{64, false}, {1, true}} {
		steps := make([]PlanStep, tc.count)
		for i := range steps {
			steps[i] = PlanStep{Step: strings.Repeat("检", 400), Status: "pending"}
		}
		body, _ := json.Marshal(PlanUpdate{Steps: steps, Append: tc.append})
		result, err := update.Run(t.Context(), model.ToolCall{Input: string(body)})
		if err != nil || result.IsError {
			t.Fatalf("%s %v", result.Content, err)
		}
	}
	state, _ := store.GetPlan(t.Context())
	if len(state.Steps) != 65 {
		t.Fatalf("kept %d steps", len(state.Steps))
	}
}

func TestCommandBurstRetainsUnreadOutputAndPartialRune(t *testing.T) {
	capture := newCapture(32)
	text := strings.Repeat("a", 1<<20+5)
	_, _ = capture.Write([]byte(text + "\xe7"))
	if tail, offset := capture.snapshot(); len(tail) > 32 || offset == 0 || !utf8.ValidString(tail) {
		t.Fatalf("tail %d offset %d", len(tail), offset)
	}
	if got := capture.drain(false); got != text {
		t.Fatalf("received %d of %d bytes", len(got), len(text))
	}
	_, _ = capture.Write([]byte("\x95\x8c"))
	if got := capture.drain(true); got != "界" {
		t.Fatalf("split rune %q", got)
	}
}

func TestTaskRegistryRetainsCompletedTasksBeyond256(t *testing.T) {
	manager := NewTaskManager(func(context.Context, TaskSpec, *TaskScope) (TaskSetup, error) {
		return TaskSetup{Model: runtimeFixture{reply: func(context.Context, model.Call) (string, error) { return "done", nil }}}, nil
	}, 1, 1)
	ctx := t.Context()
	scope := manager.Scope(ctx, "parent", ScopeOptions{})
	defer scope.Close(ctx)
	for i := range 257 {
		info, err := scope.Spawn(ctx, TaskSpec{Name: fmt.Sprintf("child_%d", i), Role: "general", Message: "Inspect"})
		if err != nil {
			t.Fatal(err)
		}
		done, err := scope.Wait(ctx, info.ID, time.Minute)
		if err != nil || done.Status != "completed" {
			t.Fatalf("task %d: %v", i, err)
		}
	}
	list, err := scope.List(ctx)
	if err != nil || len(list) != 257 {
		t.Fatalf("kept %d tasks: %v", len(list), err)
	}
}

func TestSSHCommandPreservesBurstAndReportsTransportLoss(t *testing.T) {
	text := strings.Repeat("文", 400000)
	p := sshProcess{output: newCapture(1024), done: make(chan struct{}), started: time.Now()}
	_, _ = p.output.Write([]byte(text))
	disconnected := errors.New("transport disconnected")
	p.finish(disconnected)
	got, err := p.Poll(t.Context(), time.Second)
	if !errors.Is(err, disconnected) || got.Output != text || got.Running {
		t.Fatalf("returned %d bytes, transport status: %v", len(got.Output), err)
	}
}

func TestWebSearchInheritsConfiguredBoundaries(t *testing.T) {
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{WebQueryRunes: 1500, WebResults: 75})
	request := Request{Query: strings.Repeat("搜", 1500), Count: 75}
	got, err := normalizeWebSearchRequest(ctx, request)
	if err != nil || got != request {
		t.Fatalf("got %d results, %v", got.Count, err)
	}
	request.Count++
	if _, err := normalizeWebSearchRequest(ctx, request); err == nil {
		t.Fatal("silently clamped the requested count")
	}
	request.Count = 1
	request.Query += "搜"
	if _, err := normalizeWebSearchRequest(ctx, request); err == nil {
		t.Fatal("unexpected result for oversized query")
	}
}

func TestHalfMiBHandoffPreservesTaskMessagesAndEvents(t *testing.T) {
	text := strings.Repeat("交", (512<<10)/3) + "ok"
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: savedResults{}, OutputBytes: 512 << 10})
	manager := NewTaskManager(func(_ context.Context, spec TaskSpec, child *TaskScope) (TaskSetup, error) {
		if spec.Message != text {
			return TaskSetup{}, errors.New("incomplete brief")
		}
		return TaskSetup{Model: runtimeFixture{reply: func(ctx context.Context, _ model.Call) (string, error) {
			if err := child.Send(ctx, "parent", text, false); err != nil {
				return "", err
			}
			return text, nil
		}}}, nil
	}, 1, 1)
	events := make(chan TaskEvent, 12)
	scope := manager.Scope(ctx, "parent", ScopeOptions{Event: func(_ context.Context, e TaskEvent) error {
		events <- e
		return nil
	}})
	defer scope.Close(ctx)
	input, _ := json.Marshal(TaskSpec{Name: "handoff", Role: "researcher", Message: text})
	created, err := SpawnAgent(scope).Run(ctx, model.ToolCall{Input: string(input)})
	if err != nil || created.IsError {
		t.Fatalf("spawn: %.120s %v", created.Content, err)
	}
	done, err := scope.Wait(ctx, "handoff", time.Minute)
	if err != nil || done.Status != "completed" || done.Result != text {
		t.Fatalf("completed %s, %d bytes: %v", done.Status, len(done.Result), err)
	}
	message, err := scope.Wait(ctx, "", time.Second)
	if err != nil || message.Result != text {
		t.Fatalf("parent received %d bytes: %v", len(message.Result), err)
	}
	close(events)
	seen := map[string]bool{}
	for e := range events {
		switch e.Kind {
		case "started", "reply", "completed":
			if e.Text != text || e.Truncated {
				t.Fatalf("%s event kept %d of %d bytes", e.Kind, len(e.Text), len(text))
			}
			seen[e.Kind] = true
		}
	}
	if len(seen) != 3 {
		t.Fatalf("missing events, saw %v", seen)
	}
}

func TestReadByteOffsetAndLimitAtPageBoundary(t *testing.T) {
	storage := memory.New()
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{OutputBytes: 4})
	if _, err := storage.WriteFile(ctx, "/file", []byte("x1234\nrest"), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	read := NewFiles(storage).Read()
	page, err := read.Run(ctx, model.ToolCall{Input: `{"path":"/file","byte_offset":1,"limit":1}`})
	if err != nil || page.ScriptValue != "1234" || !strings.Contains(page.ScriptDiagnostic, "byte_offset=5]") {
		t.Fatalf("read: %+v %v", page, err)
	}
}

func TestReadOffsetPastLargeLine(t *testing.T) {
	ctx := t.Context()
	storage := memory.New()
	text := strings.Repeat("x", 32<<20) + "\nlast line\n"
	if _, err := storage.WriteFile(ctx, "/large", []byte(text), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	result, err := NewFiles(storage).Read().Run(ctx, model.ToolCall{Input: `{"path":"/large","offset":2}`})
	if err != nil || result.IsError || result.Content != "last line\n" {
		t.Fatalf("read offset: %.200s, %v", result.Content, err)
	}
}

type outputRunner struct {
	*sshProcess
	starts int
}

func (p *outputRunner) Start(context.Context, Spec) (Process, error) {
	p.starts++
	return p, nil
}

func (p *outputRunner) Close() error { return nil }

func TestCommandsRetainOutputOnDisconnect(t *testing.T) {
	for _, phase := range []string{"start", "poll", "completed"} {
		t.Run(phase, func(t *testing.T) {
			store := savedResults{}
			ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: store, OutputBytes: 512 << 10})
			p := &outputRunner{sshProcess: &sshProcess{output: newCapture(1024), done: make(chan struct{}), started: time.Now()}}
			commands := NewCommands(p)
			defer commands.Close()
			spec := Spec{Command: "fixture"}
			var id string
			if phase != "start" {
				start, err := commands.Start(ctx, spec, time.Millisecond)
				if err != nil || start.IsError || start.Terminal.ID == "" {
					t.Fatalf("start: %s %v", start.Content, err)
				}
				id = start.Terminal.ID
			}
			text := strings.Repeat("文", 400000)
			_, _ = p.output.Write([]byte(text))
			p.finish(errors.New("transport disconnected"))
			close(p.done)
			if phase == "completed" {
				if err := commands.Refresh(ctx); err != nil {
					t.Fatal(err)
				}
			}
			var result CommandOutput
			var err error
			if phase == "start" {
				result, err = commands.Start(ctx, spec, time.Millisecond)
			} else {
				result, err = commands.Poll(ctx, id, "", 0)
			}
			if err != nil || !result.IsError || !strings.Contains(result.Content, "transport disconnected") ||
				strings.Contains(result.Content, "exit_code: 0") || !strings.Contains(result.Content, "read_output") {
				t.Fatalf("disconnect: %.120s %v", result.Content, err)
			}
			first, _, _ := strings.Cut(result.Content, "\n[bytes ")
			ctx = core.WithToolLimits(ctx, core.ToolLimits{Store: store, OutputBytes: len(text)})
			rest, err := ReadOutput().Run(ctx, model.ToolCall{Input: fmt.Sprintf(`{"ref":"0","offset":%d}`, len(first))})
			if err != nil || rest.IsError || !strings.HasSuffix(first+rest.Content, text) || p.starts != 1 || len(store) != 1 {
				t.Fatalf("continuation lost output: %d bytes, starts=%d saved=%d %v", len(rest.Content), p.starts, len(store), err)
			}
		})
	}
}

type failedOutputStore struct{ savedResults }

func (failedOutputStore) Put(context.Context, string) (string, error) {
	return "", errors.New("disk full")
}

func TestCommandsPreserveStatusOnSaveFailure(t *testing.T) {
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: failedOutputStore{}, OutputBytes: 8})
	p := &outputRunner{sshProcess: &sshProcess{output: newCapture(1024), done: make(chan struct{}), started: time.Now()}}
	commands := NewCommands(p)
	defer commands.Close()
	_, _ = p.output.Write([]byte(strings.Repeat("文", 100)))
	start, err := commands.Start(ctx, Spec{Command: "fixture"}, time.Millisecond)
	id := start.Terminal.ID
	if err != nil || !start.IsError || id == "" || start.Terminal.Status != "running" ||
		!strings.Contains(start.Content, "running: true") || !strings.Contains(start.Content, "disk full") || strings.Contains(start.Content, "read_output") {
		t.Fatalf("failed to keep command status: %s %v", start.Content, err)
	}
	_, _ = p.output.Write([]byte(strings.Repeat("文", 100)))
	p.markTimedOut()
	p.finish(nil)
	close(p.done)
	end, err := commands.Poll(ctx, id, "", 0)
	if err != nil || !end.IsError || !strings.Contains(end.Content, "timed_out: true") || !strings.Contains(end.Content, "exit_code:") ||
		!strings.Contains(end.Content, "disk full") || !strings.Contains(end.Content, "bytes unavailable") || p.starts != 1 {
		t.Fatalf("failed to keep exit status: %s %v", end.Content, err)
	}
}

func TestLargeToolPayloadHonorsOnlyExplicitLimits(t *testing.T) {
	type input struct {
		Text string `json:"text"`
	}
	body := strings.Repeat("x", 8<<20) + "尾"
	echo := Func(Definition{Name: "echo"}, func(_ context.Context, in input) (Result, error) {
		return TextResult(in.Text + in.Text), nil
	})
	got, err := echo.Run(t.Context(), model.ToolCall{Input: `{"text":"` + body + `"}`})
	if err != nil || got.IsError || got.Content != body+body {
		t.Fatalf("large inline result: %d bytes, %v", len(got.Content), err)
	}
	media := make([]byte, (16<<20)+1)
	for _, limit := range []int{0, len(media), len(media) - 1} {
		tool := Func(Definition{Name: "media", OutputLimit: limit}, func(context.Context, struct{}) (Result, error) {
			return MediaResult("image", media, "image/png"), nil
		})
		result, err := tool.Run(t.Context(), model.ToolCall{Input: "{}"})
		if err != nil || result.IsError != (limit == len(media)-1) || !result.IsError && len(result.Data) != len(media) {
			t.Fatalf("media limit %d, error %v: %v", limit, result.IsError, err)
		}
	}
}
