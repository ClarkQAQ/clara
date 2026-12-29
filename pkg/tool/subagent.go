package tool

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/util/errs"
)

const subagentPrefix = "clara__subagent__"

func SubagentTool(name string) bool {
	return strings.HasPrefix(name, subagentPrefix)
}

type TaskLocation struct {
	Folder  string `json:"folder"`
	Machine string `json:"machine,omitempty"`
}

type subagentSpawn struct {
	Name       string           `json:"name" description:"Unique name without slashes or surrounding spaces. The name main is reserved."`
	Task       string           `json:"task" description:"Nonblank task brief."`
	Context    string           `json:"context,omitempty" enum:"fresh,fork"`
	Role       string           `json:"role,omitempty" description:"Optional host role, such as general, explorer or reviewer."`
	Model      json.RawMessage  `json:"model,omitempty"`
	Reasoning  string           `json:"reasoning,omitempty" description:"Supported reasoning level. Overrides model.thinking."`
	Location   *TaskLocation    `json:"location,omitempty"`
	Tools      []string         `json:"tools,omitempty" description:"Direct tools or Code Mode namespaces. An empty list allows only the answer."`
	Wait       bool             `json:"wait,omitempty" description:"Wait for the answer instead of a later report."`
	Once       bool             `json:"once,omitempty" description:"Wait for the answer and archive the subagent."`
	Schema     map[string]any   `json:"schema,omitempty" description:"Reply JSON Schema with type object. Requires wait=true or once=true."`
	Sources    []DecisionSource `json:"sources,omitempty"`
	Acceptance []string         `json:"acceptance,omitempty"`
}

type subagentSend struct {
	To      string `json:"to" minLength:"1" description:"Target name. Only a subagent may send to main."`
	Message string `json:"message" minLength:"1"`
	Wait    bool   `json:"wait,omitempty" description:"Wait for the answer. Omit or use false when sending to main."`
}

type subagentUpdate struct {
	Name      string          `json:"name"`
	Model     json.RawMessage `json:"model,omitempty"`
	Reasoning json.RawMessage `json:"reasoning,omitempty"`
	Location  json.RawMessage `json:"location,omitempty"`
	Tools     json.RawMessage `json:"tools,omitempty"`
}

type subagentStop struct {
	Name    string `json:"name"`
	Archive bool   `json:"archive,omitempty"`
}

type subagentList struct {
	Archived bool `json:"archived,omitempty"`
}

type subagentAnswer struct {
	Name string `json:"name"`
}

type subagentCallKey struct{}
type subagentCall struct{ Tool }

func (t subagentCall) Run(ctx context.Context, call model.ToolCall) (Result, error) {
	return t.Tool.Run(context.WithValue(ctx, subagentCallKey{}, core.ScriptRequestID(ctx, call.ID)), call)
}

// SubagentTools exposes management only on the parent. The host publishes these
// names through the Code Mode catalog, never as direct model tools.
func SubagentTools(s *TaskScope, main bool) []Tool {
	def := func(action, description string, effect Effect) Definition {
		return Definition{Name: subagentPrefix + action, Description: description, Effects: []Effect{effect}, OutputSchema: subagentOutput(action), TaskWait: action == "spawn" || action == "send"}
	}
	send := "Send a message to main or a different, unarchived subagent."
	if main {
		send = "Send a message to a named subagent, restoring it if archived."
	}
	items := []Tool{
		subagentCall{Func(def("send", send, EffectState), s.sendSubagent)},
		Func(def("answer", "Read the latest state and answer of a named subagent immediately.", EffectRead), s.answerSubagent),
		Func(def("list", "List subagents and their tools. Set archived to include archived agents.", EffectRead), s.listSubagents),
	}
	if !main {
		return items
	}
	update := def("update", "Change an agent's model, reasoning level, folder or tools for its next request. Use null to inherit again.", EffectState)
	update.InputSchema = subagentInput(true)
	spawn := def("spawn", "Start a named agent. With wait or once, receive {text}, {result} or {error}. Otherwise receive {name, conversation, tools} and a subsequent report.", EffectState)
	spawn.InputSchema = subagentInput(false)
	return append(items,
		subagentCall{Func(spawn, s.spawnSubagent)},
		Func(update, s.updateSubagent),
		Func(def("stop", "Stop a named subagent. Optionally archive it.", EffectState), s.stopSubagent))
}

func subagentResult(value any) (Result, error) {
	b, err := json.Marshal(value)
	out := TextResult(string(b))
	out.ScriptValue = json.RawMessage(b)
	return out, err
}

func (s *TaskScope) spawnSubagent(ctx context.Context, in subagentSpawn) (Result, error) {
	if in.Schema != nil && !in.Once && !in.Wait {
		return Result{}, errors.New("schema requires wait=true or once=true")
	}
	if in.Context != "" && in.Context != "fresh" && in.Context != "fork" {
		return Result{}, errors.New("context must be fresh or fork")
	}
	if in.Role == "" {
		in.Role = s.options.DefaultRole
		if in.Role == "" {
			in.Role = "general"
		}
	}
	reply, err := newSubagentReply(in.Schema)
	if err != nil {
		return Result{}, err
	}
	spec := TaskSpec{Name: in.Name, Role: in.Role, Message: in.Task, Fork: in.Context == "fork",
		Location: in.Location, Sources: in.Sources, Acceptance: in.Acceptance,
		script: &subagentSpec{tools: recognizedSubagentTools(in.Tools, s.availableCapabilities()), reply: reply, once: in.Once}}
	if err := spec.selectModel(in.Model); err != nil {
		return Result{}, err
	}
	if in.Reasoning != "" {
		spec.Reasoning = in.Reasoning
	}
	ctx, w := withSubagentWait(ctx, in.Wait || in.Once)
	info, err := s.Spawn(ctx, spec)
	if err != nil {
		return Result{}, err
	}
	if w != nil {
		return w.await(ctx)
	}
	return s.subagentAck(ctx, info, map[string]any{"name": info.Name, "conversation": info.ID, "tools": info.Tools})
}

func (s *TaskScope) sendSubagent(ctx context.Context, in subagentSend) (Result, error) {
	if in.To == "main" {
		if s.parent == nil || in.Wait {
			return Result{}, errors.New("only a subagent may send to main, without wait")
		}
		if err := s.Send(ctx, "parent", in.Message, false); err != nil {
			return Result{}, err
		}
		return subagentResult(map[string]bool{"sent": true})
	}
	owner := s.subagentOwner()
	owner.manager.mu.Lock()
	entry := owner.lookupLocked(in.To)
	if entry == nil || entry.child == s || s.parent != nil && entry.info.Archived {
		owner.manager.mu.Unlock()
		return Result{}, errs.Wrap(errs.CodeNotFound, "to must identify another available subagent. Check clara__subagent__list", errs.ErrNotFound)
	}
	info := entry.info
	restored := entry.child == nil && info.Status != "starting"
	owner.manager.mu.Unlock()
	ctx, w := withSubagentWait(ctx, in.Wait)
	ctx = context.WithValue(ctx, subagentSenderKey{}, s)
	var err error
	if restored {
		err = owner.resumeSubagent(ctx, entry, in.Message)
	} else {
		err = owner.Send(ctx, info.ID, in.Message, false)
	}
	if err != nil {
		return Result{}, err
	}
	if w != nil {
		return w.await(ctx)
	}
	return s.subagentAck(ctx, info, map[string]bool{"sent": true})
}

func (s *TaskScope) subagentOwner() *TaskScope {
	if s.parent != nil {
		return s.parent
	}
	return s
}

func subagentNotFound() error {
	return errs.Wrap(errs.CodeNotFound, "unknown subagent name. Check clara__subagent__list with archived=true", errs.ErrNotFound)
}

func subagentState(info TaskInfo) string {
	switch info.Status {
	case "running", "starting":
		return "working"
	case "failed":
		return "failed"
	case "cancelled", "closed":
		return "stopped"
	}
	return "idle"
}

func (s *TaskScope) answerSubagent(_ context.Context, in subagentAnswer) (Result, error) {
	s.manager.mu.Lock()
	entry := s.subagentOwner().lookupLocked(in.Name)
	if entry == nil {
		s.manager.mu.Unlock()
		return Result{}, subagentNotFound()
	}
	info := entry.info
	s.manager.mu.Unlock()
	response := map[string]any{"state": subagentState(info)}
	if info.Error != "" {
		response["text"] = info.Error
	} else if info.Status == "completed" {
		response["text"] = info.Result
		if info.Structured != nil {
			response["result"] = info.Structured
		}
	}
	return subagentResult(response)
}

func (s *TaskScope) listSubagents(ctx context.Context, in subagentList) (Result, error) {
	infos, err := s.subagentOwner().List(ctx)
	if err != nil {
		return Result{}, err
	}
	list := make([]subagentRow, 0, len(infos))
	for _, info := range infos {
		if info.Archived && !in.Archived {
			continue
		}
		list = append(list, info.row(s.parent == nil))
	}
	response := map[string]any{"agents": list}
	if s.parent == nil {
		response["tools"] = subagentOffers(s.availableCapabilities())
	}
	return subagentResult(response)
}

func (s *TaskScope) stopSubagent(ctx context.Context, in subagentStop) (Result, error) {
	m := s.manager
	m.mu.Lock()
	entry := s.lookupLocked(in.Name)
	if entry == nil {
		m.mu.Unlock()
		return Result{}, subagentNotFound()
	}
	if entry.info.Status == "starting" {
		m.mu.Unlock()
		return Result{}, errs.ErrBusy
	}
	if in.Archive {
		entry.info.Archived = true
		entry.dirty = true
	}
	entry.quiet = true
	s.consumeLocked(entry.info.ID)
	if entry.info.Status != "running" {
		m.mu.Unlock()
		return subagentResult(map[string]bool{"stopped": true})
	}
	run, done := entry.run, entry.done
	m.mu.Unlock()
	run.Cancel()
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-done:
		return subagentResult(map[string]bool{"stopped": true})
	}
}

func (s *TaskScope) updateSubagent(ctx context.Context, in subagentUpdate) (Result, error) {
	m := s.manager
	m.mu.Lock()
	entry := s.lookupLocked(in.Name)
	m.mu.Unlock()
	if entry == nil {
		return Result{}, subagentNotFound()
	}
	entry.inputMu.Lock()
	defer entry.inputMu.Unlock()
	m.mu.Lock()
	if m.tasks[entry.info.ID] != entry || entry.spec.script == nil {
		m.mu.Unlock()
		return Result{}, subagentNotFound()
	}
	if entry.info.Status == "starting" {
		m.mu.Unlock()
		return Result{}, errs.ErrBusy
	}
	spec := entry.spec
	m.mu.Unlock()
	options := *spec.script
	spec.script = &options
	if err := spec.selectModel(in.Model); err != nil {
		return Result{}, err
	}
	if in.Reasoning != nil {
		spec.Reasoning = ""
		if err := json.Unmarshal(in.Reasoning, &spec.Reasoning); err != nil {
			return Result{}, err
		}
	}
	if in.Location != nil {
		spec.Location = nil
		if err := json.Unmarshal(in.Location, &spec.Location); err != nil {
			return Result{}, err
		}
	}
	if in.Tools != nil {
		options.tools = nil
		if err := json.Unmarshal(in.Tools, &options.tools); err != nil {
			return Result{}, err
		}
		options.tools = recognizedSubagentTools(options.tools, s.availableCapabilities())
	}
	child := entry.child
	if child == nil {
		child = &TaskScope{manager: m, parent: s, path: s.path + "/" + spec.Name, id: entry.info.ID, options: s.options, depth: s.depth + 1, lifetime: s.lifetime}
	}
	next, err := m.setup(ctx, spec, child)
	if err != nil {
		return Result{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.configure == nil {
		allowed, err := s.subagentPermissions(spec, next)
		if err != nil {
			return Result{}, err
		}
		entry.spec = spec
		entry.info.applyTaskSettings(spec, next, allowed)
	} else if err := entry.configure(spec, next); err != nil {
		return Result{}, err
	}
	entry.dirty = true
	result := map[string]any{"updated": true, "note": "Changes apply from the next model request."}
	if in.Tools != nil {
		result["tools"] = entry.info.Tools
	}
	return subagentResult(result)
}

func subagentNamespace(name string) string {
	switch name {
	case "read", "view", "write", "edit", "shell", "handoff":
		return name
	case "bash", "exec_command", "write_stdin", "spawn_agent", "subagent_task", "send_message", "followup_task", "wait_agent", "list_agents", "close_agent", "interrupt_agent":
		return ""
	}
	return core.ScriptNamespace(name)
}

func subagentCapabilities(names []string) []string {
	available := []string{"codemode", "handoff"}
	for _, name := range names {
		ns := subagentNamespace(name)
		if ns != "" && !SubagentTool(name) && !slices.Contains(available, ns) {
			available = append(available, ns)
		}
	}
	slices.Sort(available)
	return available
}

func (s *TaskScope) availableCapabilities() []string {
	tools := s.options.AllowedTools
	if s.options.MCPTools != nil {
		tools = append(slices.Clone(tools), toolNames(s.options.MCPTools(nil))...)
	}
	return subagentCapabilities(tools)
}

func (s *TaskScope) subagentPermissions(spec TaskSpec, setup TaskSetup) ([]string, error) {
	if err := spec.checkProvider(setup); err != nil {
		return nil, err
	}
	allowed := []string{}
	for _, name := range append(toolNames(permittedTools(setup.Tools, s.options.AllowedTools)), setup.DynamicToolNames...) {
		if !slices.Contains(s.options.AllowedTools, name) {
			continue
		}
		if spec.script != nil {
			if SubagentTool(name) && name != subagentPrefix+"send" && name != subagentPrefix+"answer" && name != subagentPrefix+"list" {
				continue
			}
			ns, requested := subagentNamespace(name), spec.script.tools
			if ns == "" || requested != nil && (len(requested) == 0 || !SubagentTool(name) && !slices.Contains(requested, ns)) {
				continue
			}
		}
		allowed = append(allowed, name)
	}
	return append(allowed, toolNames(s.subagentMCP(spec.Role, spec.script, setup.Model))...), nil
}

func (s *TaskScope) subagentMCP(role string, script *subagentSpec, language model.LanguageModel) []Tool {
	if script == nil || s.options.MCPTools == nil {
		return nil
	}
	var tools []Tool
	for _, remote := range s.options.MCPTools(language) {
		info := remote.Info()
		if role != "general" && info.Effect != EffectRead {
			continue
		}
		if script.tools == nil || slices.Contains(script.tools, core.ScriptNamespace(info.Name)) {
			tools = append(tools, remote)
		}
	}
	return tools
}

func (info *TaskInfo) applyTaskSettings(spec TaskSpec, setup TaskSetup, allowed []string) {
	info.Model, info.Location = setup.ModelName, spec.Location
	if spec.script != nil {
		info.Tools = grantedSubagentTools(spec.script.tools, allowed)
		info.inherited = spec.script.tools == nil
		if spec.script.reply != nil {
			info.Tools = append(info.Tools, "reply")
		}
		thinking := setup.Effort
		if thinking == "" || thinking == "none" {
			thinking = "off"
		}
		info.choice = &subagentModelChoice{Provider: setup.Provider, Model: setup.ModelName, Thinking: thinking}
	}
}
