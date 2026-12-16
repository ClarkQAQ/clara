package deviceagent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"clara/pkg/appwire"
	acp "github.com/coder/acp-go-sdk"
)

type worker struct {
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	conn         *acp.ClientSideConnection
	planWorkflow bool
	runtimeModes bool

	opMu    sync.Mutex
	created map[string]sessionSnapshot
	mu      sync.Mutex
	open    map[string]appwire.Session
	runs    map[string]*execution
}

type activeTurn struct {
	Images      *appwire.TurnImages `json:"images,omitempty"`
	Activity    []appwire.Cell      `json:"activity,omitempty"`
	ID          string              `json:"id"`
	RuntimeMode string              `json:"runtimeMode"`
	StartedAt   int64               `json:"startedAt"`
	Prompt      string              `json:"prompt"`
	Text        string              `json:"text"`
	Streaming   bool                `json:"streaming"`
	Thought     string              `json:"thought"`
	Tools       []appwire.Activity  `json:"tools"`
	Questions   []appwire.Question  `json:"questions,omitempty"`
	Error       string              `json:"error,omitempty"`
}

type execution struct {
	activeTurn
	answer chan map[string]any
	done   bool
	ready  chan struct{}
	cancel context.CancelFunc
}

func startWorker(ctx, parent context.Context, binary, home, managed string, env []string) (*worker, error) {
	lifetime, stop := context.WithCancel(parent)
	worker := &worker{
		ctx: lifetime, cancel: stop, done: make(chan struct{}),
		open: map[string]appwire.Session{}, runs: map[string]*execution{}, created: map[string]sessionSnapshot{},
	}
	child := exec.CommandContext(lifetime, binary, "__desktop_acp", managed)
	child.Dir, child.Env, child.Stderr = home, env, os.Stderr
	child.Cancel = func() error { return child.Process.Signal(syscall.SIGTERM) }
	child.WaitDelay = 3 * time.Second
	input, err := child.StdinPipe()
	if err != nil {
		stop()
		return nil, err
	}
	output, err := child.StdoutPipe()
	if err != nil {
		stop()
		_ = input.Close()
		return nil, err
	}
	if err := child.Start(); err != nil {
		stop()
		_ = input.Close()
		_ = output.Close()
		return nil, err
	}
	worker.conn = acp.NewClientSideConnection(worker, input, output)
	go func() {
		defer close(worker.done)
		_ = child.Wait()
	}()
	initializeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	response, err := worker.conn.Initialize(initializeCtx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientCapabilities: acp.ClientCapabilities{
			Meta:        map[string]any{appwire.Capability: appwire.Version, appwire.PlanCapability: true, appwire.RuntimeCapability: true},
			Elicitation: &acp.ElicitationCapabilities{Form: &acp.ElicitationFormCapabilities{}},
		},
		ClientInfo: &acp.Implementation{Name: "clara-device-agent", Version: "1"},
	})
	if err != nil {
		worker.close()
		return nil, err
	}
	version, _ := response.AgentCapabilities.Meta[appwire.Capability].(float64)
	if int(version) != appwire.Version {
		worker.close()
		return nil, errors.New("missing required ACP extensions in Clara Code")
	}
	worker.planWorkflow, _ = response.AgentCapabilities.Meta[appwire.PlanCapability].(bool)
	worker.runtimeModes, _ = response.AgentCapabilities.Meta[appwire.RuntimeCapability].(bool)
	return worker, nil
}

func (w *worker) close() {
	w.cancel()
	<-w.done
}

func (w *worker) exited() bool {
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}

func (w *worker) extension(ctx context.Context, method string, request appwire.Request, response any) error {
	raw, err := w.conn.CallExtension(ctx, appwire.Prefix+method, request)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, response)
}

func (w *worker) SessionUpdate(_ context.Context, note acp.SessionNotification) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	run := w.runs[string(note.SessionId)]
	if run == nil || run.done {
		return nil
	}
	update := note.Update
	switch {
	case update.AgentMessageChunk != nil && update.AgentMessageChunk.Content.Text != nil:
		run.Text += update.AgentMessageChunk.Content.Text.Text
		run.Streaming = true
	case update.AgentThoughtChunk != nil && update.AgentThoughtChunk.Content.Text != nil:
		run.Thought += update.AgentThoughtChunk.Content.Text.Text
		run.Streaming = false
	case update.ToolCall != nil:
		run.Streaming = false
		item := update.ToolCall
		title, _ := item.Meta[appwire.Namespace+"title"].(string)
		detail, _ := item.Meta[appwire.Namespace+"detail"].(string)
		run.Tools = append(run.Tools, appwire.Activity{
			ID: string(item.ToolCallId), Name: item.Title, Title: title, Detail: detail, Status: string(item.Status),
		})
	case update.ToolCallUpdate != nil:
		item := update.ToolCallUpdate
		for i := len(run.Tools) - 1; i >= 0; i-- {
			tool := &run.Tools[i]
			if tool.ID != string(item.ToolCallId) {
				continue
			}
			if item.Status != nil {
				tool.Status = string(*item.Status)
			}
			for _, content := range item.Content {
				if content.Content != nil && content.Content.Content.Text != nil {
					tool.Output += content.Content.Content.Text.Text
				}
			}
			break
		}
	}
	return nil
}

func (w *worker) UnstableCreateElicitation(ctx context.Context, request acp.UnstableCreateElicitationRequest) (acp.UnstableCreateElicitationResponse, error) {
	if request.Form == nil {
		return acp.UnstableCreateElicitationResponse{}, acp.NewMethodNotFound("elicitation mode")
	}
	sid, _ := request.Form.Meta[appwire.Namespace+"sessionId"].(string)
	raw, _ := json.Marshal(request.Form.Meta[appwire.Namespace+"questions"])
	var questions []struct {
		appwire.Question
		QuestionText string `json:"question"`
	}
	if json.Unmarshal(raw, &questions) != nil || len(questions) == 0 {
		return acp.UnstableCreateElicitationResponse{}, acp.NewInvalidParams("missing device question")
	}
	w.mu.Lock()
	run := w.runs[sid]
	if run == nil || run.done || run.answer != nil {
		w.mu.Unlock()
		return acp.UnstableCreateElicitationResponse{}, acp.NewInvalidParams("device has no active prompt")
	}
	for _, item := range questions {
		if item.Text == "" {
			item.Text = item.QuestionText
		}
		run.Questions = append(run.Questions, item.Question)
	}
	answer := make(chan map[string]any, 1)
	run.answer = answer
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		run.answer, run.Questions = nil, nil
		w.mu.Unlock()
	}()
	select {
	case value := <-answer:
		if value == nil {
			return acp.UnstableCreateElicitationResponse{Decline: &acp.UnstableCreateElicitationDecline{Action: "decline"}}, nil
		}
		return acp.UnstableCreateElicitationResponse{Accept: &acp.UnstableCreateElicitationAccept{Action: "accept", Content: value}}, nil
	case <-w.ctx.Done():
		return acp.UnstableCreateElicitationResponse{}, w.ctx.Err()
	case <-ctx.Done():
		return acp.UnstableCreateElicitationResponse{}, ctx.Err()
	}
}

func (w *worker) answer(session string, answers map[string]string, dismiss bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	run := w.runs[session]
	if run == nil || run.answer == nil {
		return fail("question_closed", "The question is no longer pending")
	}
	var result map[string]any
	if !dismiss {
		result = make(map[string]any, len(answers))
		for _, question := range run.Questions {
			value := strings.TrimSpace(answers[question.ID])
			if value == "" || len(value) > 4096 {
				return errInvalid
			}
			if len(question.Options) > 0 && !slices.ContainsFunc(question.Options, func(option appwire.QuestionOption) bool { return option.Label == value && value != "Other" }) {
				result[question.ID] = "Other"
				result[question.ID+".other"] = value
			} else {
				result[question.ID] = value
			}
		}
	}
	select {
	case run.answer <- result:
		return nil
	default:
		return fail("question_closed", "The question is no longer pending")
	}
}

func (w *worker) setPlanMode(ctx context.Context, session string, enabled *bool) error {
	var result struct{}
	if err := w.extension(ctx, "session/plan_mode", appwire.Request{SessionID: session, PlanMode: enabled}, &result); err != nil {
		return err
	}
	w.mu.Lock()
	if item, ok := w.open[session]; ok {
		item.PlanMode = enabled
		w.open[session] = item
	}
	w.mu.Unlock()
	return nil
}

func (w *worker) configure(ctx context.Context, session appwire.Session, input callParams) error {
	sid := acp.SessionId(session.ID)
	set := func(key, value string) error {
		_, err := w.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{
			ValueId: &acp.SetSessionConfigOptionValueId{SessionId: sid, ConfigId: acp.SessionConfigId(key), Value: acp.SessionConfigValueId(value)},
		})
		return err
	}
	planning := session.PlanMode != nil && *session.PlanMode
	if input.Plan != nil {
		planning = *input.Plan
	}
	mode := "agent"
	planAction := input.ApprovePlan != "" || input.ResumePlan != ""
	if planning && !planAction {
		mode = "plan"
	}
	if !w.planWorkflow {
		if err := set("mode", mode); err != nil {
			return err
		}
	} else if input.Plan != nil && !planAction {
		if err := w.setPlanMode(ctx, session.ID, input.Plan); err != nil {
			return err
		}
	}
	if input.Model != "" {
		encoded, _ := json.Marshal([2]string{"cloud", input.Model})
		if err := set("model", base64.RawURLEncoding.EncodeToString(encoded)); err != nil {
			return fail("model_unavailable", "The selected model is unavailable")
		}
	}
	if input.RuntimeMode != nil && *input.RuntimeMode != session.Selection.RuntimeMode {
		if !w.runtimeModes {
			return fail("runtime_unavailable", "This version of Clara Code does not support runtime modes")
		}
		mode := *input.RuntimeMode
		if mode == "" {
			mode = "standard"
		}
		if err := set("runtime_mode", mode); err != nil {
			return fail("runtime_unavailable", "The selected runtime mode is unavailable")
		}
	}
	if input.Effort != "" {
		if err := set(mode+"_effort", "effort:"+input.Effort); err != nil {
			return fail("reasoning_unavailable", "The selected reasoning effort is unavailable")
		}
	}
	return nil
}

func (w *worker) prompt(ctx context.Context, session string, input callParams, id string) {
	blocks := make([]acp.ContentBlock, 0, len(input.Images)+1)
	if strings.TrimSpace(input.Text) != "" {
		blocks = append(blocks, acp.TextBlock(input.Text))
	}
	names := make([]string, 0, len(input.Images))
	for _, image := range input.Images {
		names = append(names, image.Filename)
		blocks = append(blocks, acp.ContentBlock{Image: &acp.ContentBlockImage{
			Type: "image", Data: image.Data, MimeType: image.MediaType,
		}})
	}
	request := acp.PromptRequest{SessionId: acp.SessionId(session), Prompt: blocks}
	switch {
	case input.ApprovePlan != "":
		request.Meta = map[string]any{appwire.ApprovePlan: input.ApprovePlan}
		if input.Plan != nil {
			request.Meta[appwire.PlanModeAfterApproval] = *input.Plan
		}
	case input.ResumePlan != "":
		request.Meta = map[string]any{appwire.ResumePlan: input.ResumePlan}
	case len(names) != 0:
		// The ACP SDK drops per-block metadata when marshaling images.
		request.Meta = map[string]any{appwire.ImageFilenames: names}
	}
	response, err := w.conn.Prompt(ctx, request)
	w.mu.Lock()
	defer w.mu.Unlock()
	run := w.runs[session]
	if run == nil || run.ID != id {
		return
	}
	run.cancel()
	run.done = true
	close(run.ready)
	if runID, _ := response.Meta[appwire.Namespace+"runId"].(string); runID != "" {
		run.ID = runID
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		run.Error = err.Error()
	}
}

func (w *worker) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{Outcome: "cancelled"}}}, nil
}

func (w *worker) ReadTextFile(context.Context, acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, acp.NewMethodNotFound("fs/read_text_file")
}

func (w *worker) WriteTextFile(context.Context, acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, acp.NewMethodNotFound("fs/write_text_file")
}

func (w *worker) CreateTerminal(context.Context, acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, acp.NewMethodNotFound("terminal/create")
}

func (w *worker) KillTerminal(context.Context, acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, acp.NewMethodNotFound("terminal/kill")
}

func (w *worker) TerminalOutput(context.Context, acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, acp.NewMethodNotFound("terminal/output")
}

func (w *worker) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, acp.NewMethodNotFound("terminal/release")
}

func (w *worker) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, acp.NewMethodNotFound("terminal/wait_for_exit")
}
