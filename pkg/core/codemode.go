package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"

	"clara/pkg/codemode"
	"clara/pkg/model"
	"clara/pkg/util/id"
)

// CodeMode is scoped to one run. Hosts commit Pending with their active turn.
type CodeMode struct {
	Subagents interface {
		RestoreSubagents(map[string][]byte) error
		CheckpointSubagents() (map[string][]byte, error)
	}
	// FinalTool identifies an ordered submission such as an independent verdict.
	FinalTool string
	Recover   func(context.Context, model.ToolCall) (any, error)
	Pending   json.RawMessage
	Save      func(context.Context, json.RawMessage) error
	Store     map[string]json.RawMessage
	resume    *scriptRun
	queue     []*scriptRun
	children  map[string][]byte
	failure   error
}

// ErrScriptInterrupted stops the host before another model step can repeat a call.
var ErrScriptInterrupted = errors.New("script interrupted")

type scriptInvocation struct{}

// ScriptRequestID scopes a receipt to one invocation, even when a provider
// reuses its tool-call IDs across different turns or workers.
func ScriptRequestID(ctx context.Context, callID string) string {
	if key, ok := ctx.Value(scriptInvocation{}).(string); ok && key != "" {
		return key + "/" + callID
	}
	return callID
}

type ScriptReceipt struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Args       json.RawMessage `json:"args,omitempty"`
	Text       string          `json:"text,omitempty"`
	Error      string          `json:"error,omitempty"`
	Metadata   string          `json:"metadata,omitempty"`
	Diagnostic string          `json:"diagnostic,omitempty"`
	Stop       bool            `json:"stop,omitempty"`
	Rejected   bool            `json:"rejected,omitempty"`
}

type scriptRun struct {
	ID       string                     `json:"id"`
	Children map[string][]byte          `json:"children,omitempty"`
	Journal  codemode.Journal           `json:"journal"`
	Receipts map[string]ScriptReceipt   `json:"receipts,omitempty"`
	Values   map[string]json.RawMessage `json:"values,omitempty"`
	Posted   map[string]bool            `json:"posted,omitempty"`
	Answers  map[string]json.RawMessage `json:"answers,omitempty"`
}

type ScriptMetadata struct {
	OutputRef        string          `json:"script_output_ref,omitempty"`
	OutputBytes      int64           `json:"script_output_bytes,omitempty"`
	OutputIncomplete bool            `json:"script_output_incomplete,omitempty"`
	ID               string          `json:"script_id,omitempty"`
	Blocked          json.RawMessage `json:"script_blocked,omitempty"`
	Images           []string        `json:"script_images,omitempty"`
	// When a host resolves references, keep their positions relative to inline images.
	ImageOffsets  []int                      `json:"script_image_offsets,omitempty"`
	InlineIndices []int                      `json:"script_inline_indices,omitempty"`
	Resumed       bool                       `json:"script_resumed,omitempty"`
	Complete      bool                       `json:"script_complete,omitempty"`
	Calls         []ScriptReceipt            `json:"script_calls,omitempty"`
	Store         map[string]json.RawMessage `json:"script_store"`
	Waiting       json.RawMessage            `json:"script_waiting,omitempty"`
	Handoff       string                     `json:"handoff,omitempty"`
}

// SavedScriptReceipts covers a crash between the durable receipt and host activity update.
func SavedScriptReceipts(raw json.RawMessage) map[string]ScriptReceipt {
	var saved struct {
		Receipts map[string]ScriptReceipt `json:"receipts"`
	}
	if json.Unmarshal(raw, &saved) != nil {
		return nil
	}
	return saved.Receipts
}

func ScriptDetails(metadata string) ScriptMetadata {
	var data ScriptMetadata
	if metadata != "" {
		_ = json.Unmarshal([]byte(metadata), &data)
	}
	return data
}

func scriptJSON(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}

func (s *CodeMode) load(messages []Message) error {
	state, err := scriptHistory(messages)
	if err != nil {
		return err
	}
	if state.Store != nil {
		s.Store = state.Store
	}
	waits := state.Waits
	if len(s.Pending) > 0 {
		var pending scriptRun
		if err := json.Unmarshal(s.Pending, &pending); err != nil {
			return err
		}
		s.children, pending.Children = pending.Children, nil
		s.queue = append(s.queue, &pending)
		waits = slices.DeleteFunc(waits, func(w scriptWait) bool { return w.ID == pending.ID })
	}
	if s.Subagents != nil {
		snapshots := SubagentHistory(messages)
		if snapshots == nil {
			snapshots = s.children
		} else {
			maps.Copy(snapshots, s.children)
		}
		if err := s.Subagents.RestoreSubagents(snapshots); err != nil {
			return err
		}
	}
	for _, w := range waits {
		if len(w.Answers) == 0 {
			continue
		}
		var run scriptRun
		if err := json.Unmarshal(w.Run, &run); err != nil {
			return err
		}
		run.Answers = w.Answers
		s.queue = append(s.queue, &run)
	}
	s.advance()
	return nil
}

// SubagentHistory folds the last durable state of each helper, including archived ones.
func SubagentHistory(messages []Message) map[string][]byte {
	var snapshots map[string][]byte
	for _, message := range messages {
		if message.Metadata == nil || len(message.Metadata.Subagents) == 0 {
			continue
		}
		if snapshots == nil {
			snapshots = make(map[string][]byte)
		}
		maps.Copy(snapshots, message.Metadata.Subagents)
	}
	return snapshots
}

// Carry changes in the active script until the host commits the entire step.
func (s *CodeMode) collectSubagents() error {
	if s.Subagents == nil {
		return nil
	}
	delta, err := s.Subagents.CheckpointSubagents()
	if err != nil {
		return err
	}
	if s.children == nil {
		s.children = delta
	} else {
		maps.Copy(s.children, delta)
	}
	return nil
}

func (s *CodeMode) checkpointSubagents(messages []Message) error {
	if len(messages) == 0 {
		return nil
	}
	if err := s.collectSubagents(); err != nil || len(s.children) == 0 {
		return err
	}
	last := &messages[len(messages)-1]
	var meta model.MessageMetadata
	if last.Metadata != nil {
		meta = *last.Metadata
	}
	meta.Subagents, s.children = s.children, nil
	last.Metadata = &meta
	return nil
}

func (s *CodeMode) advance() {
	s.resume = nil
	if len(s.queue) > 0 {
		s.resume, s.queue = s.queue[0], s.queue[1:]
	}
}

func (s *CodeMode) attempt() *streamAttempt {
	if s.resume == nil {
		return nil
	}
	call := ToolCallContent{ToolCallID: id.New("call"), ToolName: "codemode", Input: string(scriptJSON(map[string]string{"code": s.resume.Journal.Code}))}
	return &streamAttempt{response: Response{FinishReason: FinishReasonToolCalls}, rawToolCalls: []rawToolCall{{toolCall: call}}}
}

// HandoffBoundary returns the last successful handoff in call order and the
// first index after its entire tool round. Queued input starts at that boundary.
func HandoffBoundary(messages []Message) (int, string) {
	for i, m := range slices.Backward(messages) {
		if m.Role != MessageRoleTool {
			continue
		}
		for _, p := range slices.Backward(m.Content) {
			part, ok := model.AsMessagePart[ToolResultPart](p)
			if !ok || !strings.Contains(part.ClientMetadata, `"handoff"`) {
				continue
			}
			note := ScriptDetails(part.ClientMetadata).Handoff
			if note == "" {
				continue
			}
			end := i + 1
			for end < len(messages) && messages[end].Role == MessageRoleTool {
				end++
			}
			return end, note
		}
	}
	return 0, ""
}

// HandoffMessages projects the model context without changing the transcript.
func HandoffMessages(messages []Message) []Message {
	end, note := HandoffBoundary(messages)
	if end == 0 {
		return messages
	}
	var out []Message
	for _, m := range messages[:end] {
		if m.Role == MessageRoleSystem || m.Role == model.MessageRoleDeveloper {
			out = append(out, m)
		}
	}
	out = append(out, model.NewUserMessage(note))
	return append(out, messages[end:]...)
}

type scriptTool struct {
	AgentTool
	callable map[string]AgentTool
}

func (t scriptTool) Info() ToolInfo {
	info := t.AgentTool.Info()
	info.OutputSchema = json.RawMessage(`{"type":"string"}`)
	return info
}

func handoffTool() AgentTool {
	type input struct {
		Text string `json:"text" minLength:"1" description:"Nonblank handoff summary."`
	}
	return model.NewAgentTool("handoff", "Call directly only when the user requests a handoff. After this tool round, the conversation continues in fresh context with your text as its first message. The transcript remains available. Include the goal, progress, decisions, open work and relevant paths.", func(_ context.Context, in input, _ ToolCall) (ToolResponse, error) {
		if strings.TrimSpace(in.Text) == "" {
			return NewTextErrorResponse("handoff requires nonblank text"), nil
		}
		return model.WithResponseMetadata(model.NewTextResponse("Handing off to fresh context."), ScriptMetadata{Handoff: in.Text}), nil
	})
}

// ScriptNamespace identifies a tool group for discovery and delegated permissions.
func ScriptNamespace(name string) string {
	if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
		if server, _, found := strings.Cut(rest, "__"); found {
			return "mcp__" + server
		}
	}
	if i := strings.LastIndex(name, "__"); i > 0 {
		return name[:i]
	}
	switch name {
	case "read", "view", "write", "edit", "shell", "reply":
		return ""
	case "mcp_search":
		return "mcp"
	case "spawn_agent", "send_message", "followup_task", "wait_agent", "list_agents", "close_agent", "interrupt_agent", "subagent_task":
		return "agents"
	case "glob", "grep", "list", "stat", "mkdir", "move", "remove", "copy", "fs_instructions":
		return "files"
	}
	return "clara"
}

// CodeModeAvailable excludes empty grants and tasks that can only return a structured reply.
func CodeModeAvailable(items []AgentTool) bool {
	for _, item := range items {
		if item != nil {
			name := item.Info().Name
			if name != "reply" && scriptCallable(name) {
				return true
			}
		}
	}
	return false
}

func callableTools(items []AgentTool, active []string, disabled bool) []AgentTool {
	tools := filterAgentTools(items, active, disabled)
	return slices.DeleteFunc(tools, func(t AgentTool) bool { return !scriptCallable(t.Info().Name) })
}

// CodeModeDefinitions returns the same declarations used for a provider request.
func CodeModeDefinitions(items []AgentTool) []ToolInfo {
	return ScriptDefinitions(items, true)
}

// ScriptDefinitions excludes handoff when the child was not granted it.
func ScriptDefinitions(items []AgentTool, handoff bool) []ToolInfo {
	tools := callableTools(items, nil, false)
	if CodeModeAvailable(tools) {
		tools = (&CodeMode{}).tools(nil, tools, AgentStreamCall{}, !handoff)
	}
	var definitions []ToolInfo
	for _, tool := range tools {
		definitions = append(definitions, toolDefinition(tool))
	}
	return definitions
}

func namespaceDescription(ns string) string {
	switch ns {
	case "clara__terminal":
		return "Share interactive terminal windows with the user and other agents."
	case "clara__subagent":
		return "Coordinate work with named agents."
	case "files":
		return "Inspect, search and manage workspace files and directories."
	case "mcp":
		return "Find configured MCP tools."
	case "clara":
		return "Use Clara capabilities available in this session."
	case "agents":
		return "Use host task controls."
	default:
		if strings.HasPrefix(ns, "mcp__") {
			return "Call tools on this MCP server."
		}
		return ""
	}
}

func scriptCallable(name string) bool {
	switch name {
	case "bash", "exec_command", "write_stdin", "codemode", "handoff":
		return false
	}
	return name != ""
}

// CodeModeSection describes the current script catalog separately from the
// fixed tool definition, so capability changes need only replace this section.
func CodeModeSection(items []AgentTool) string {
	direct, namespaces := map[string]bool{}, map[string]bool{}
	for _, t := range items {
		if t == nil {
			continue
		}
		name := t.Info().Name
		if !scriptCallable(name) {
			continue
		}
		if ns := ScriptNamespace(name); ns != "" {
			namespaces[ns] = true
		} else {
			direct[name] = true
		}
	}
	lines := []string{"<codemode>", "Use scripts for tools not offered directly. Batch independent calls with Promise.allSettled."}
	if direct["read"] {
		lines = append(lines, "tools.read returns page text.")
	}
	if direct["view"] {
		lines = append(lines, "Inspect images with image(await tools.view({path})) or image(blocks) for an array.")
	}
	if direct["shell"] {
		lines = append(lines, "tools.shell returns {output, exitCode, truncated, fullOutputPath?}. Check exitCode even when the call resolves.")
	}
	if len(namespaces) != 0 {
		lines = append(lines, "Available namespaces:")
		// Pi Roam shares 4096 UTF-16 units across these lines. Always keep every name.
		remaining := 4096
		for ns := range namespaces {
			remaining -= len(utf16.Encode([]rune(ns))) + 3
		}
		width := remaining/len(namespaces) - 3
		for _, ns := range slices.Sorted(maps.Keys(namespaces)) {
			line := "- " + ns
			if description := namespaceDescription(ns); description != "" && width > 1 {
				if len(description) > width {
					description = strings.TrimSpace(description[:width-1]) + "…"
				}
				line += " — " + description
			}
			lines = append(lines, line)
		}
	}
	return strings.Join(append(lines, "</codemode>"), "\n")
}

const codeModeDescription = `Run JavaScript in a sandbox. Supply the body of an async function without code fences. Top-level await and return are supported. There are no Node or browser APIs, filesystem globals, fetch or timers. Use await tools.name(args) for host operations.
Use return await api("name") to check uncertain arguments or return types before calling or retrying. Combine names, namespaces and {query:"task", namespace:"group"} in api(). For programmatic discovery use ALL_TOOLS, searchTools, describeTool or describeNamespace. Failures reject unless reported in the returned value.
Use return, text(value) or console.log(value) for text. Interleave text() and image() in display order. Pass image(block) or image(dataURL), including image blocks in MCP content. Never print base64. Use exit() to finish and store(key,value) and load(key) across scripts. An optional first line // @options: {"timeout_ms":60000,"max_output_tokens":2000} sets a deadline in milliseconds and an output preview budget.`

func (s *CodeMode) tools(a *agent, tools []AgentTool, opts AgentStreamCall, disableHandoff bool) []AgentTool {
	var direct []AgentTool
	var catalog []codemode.Tool
	first := make(map[string]int)
	byName := make(map[string]AgentTool)
	for _, t := range tools {
		info := toolDefinition(t)
		ns := ScriptNamespace(info.Name)
		if ns == "" {
			direct = append(direct, t)
		}
		byName[info.Name] = t
		item := codemode.Tool{Name: info.Name, Group: ToolGroup(info.Name), Direct: ns == "", Namespace: ns, Description: info.Description, Schema: scriptJSON(info.InputSchema), OutputSchema: info.OutputSchema}
		if _, seen := first[ns]; ns != "" && !seen {
			first[ns] = len(catalog)
		}
		catalog = append(catalog, item)
	}
	for ns, i := range first {
		item := &catalog[i]
		item.NamespaceDescription = namespaceDescription(ns)
		switch ns {
		case "clara__terminal":
			item.Aliases = []string{"terminals"}
			var tips []string
			if byName[ns+"__read"] != nil {
				tips = append(tips, "Agents share one incremental read position per window.")
			}
			if byName[ns+"__capture"] != nil {
				tips = append(tips, "Capture inspects the screen without advancing the cursor.")
			}
			if byName[ns+"__open"] != nil && byName[ns+"__list"] != nil {
				tips = append(tips, "Check existing windows before opening a new one.")
			}
			if byName[ns+"__send"] != nil {
				tips = append(tips, "Send keys to the same window for follow-ups.")
			}
			if byName[ns+"__open"] != nil || byName[ns+"__send"] != nil || byName[ns+"__read"] != nil {
				tips = append(tips, "A wait timeout leaves the program running.")
			}
			item.Instructions = strings.Join(tips, " ")
		case "clara__subagent":
			item.Aliases = []string{"subagents"}
			if byName[ns+"__send"] != nil {
				item.Instructions = "Use agent names for messages."
			}
			if byName[ns+"__spawn"] != nil {
				item.Instructions = strings.TrimSpace(item.Instructions + " Spawn reports asynchronously. Do not poll. Use wait:true for an immediate answer or once:true to wait and archive. Waiting returns {text}, {result} or {error}. Supply an object schema for structured reply. Grant direct tools or whole namespaces with tools. Use context:'fork' for prior history.")
			}
		}
	}
	type input struct {
		Code string `json:"code" description:"JavaScript async function body. Top-level await and return are supported."`
	}
	code := model.NewAgentTool("codemode", codeModeDescription, func(ctx context.Context, in input, call ToolCall) (ToolResponse, error) {
		return s.execute(ctx, a, opts, call.ID, in.Code, catalog, byName)
	})
	direct = append(direct, scriptTool{AgentTool: code, callable: byName})
	if !disableHandoff {
		direct = append(direct, scriptTool{AgentTool: handoffTool()})
	}
	return filterAgentTools(direct, nil, false)
}

type outputKind uint8

const (
	scriptUnspecified outputKind = iota
	scriptText
	scriptStructured
)

func scriptOutput(raw json.RawMessage) outputKind {
	if len(raw) == 0 {
		return scriptUnspecified
	}
	var schema struct{ Type string }
	if json.Unmarshal(raw, &schema) == nil && schema.Type == "string" {
		return scriptText
	}
	return scriptStructured
}

func scriptValue(r ToolResponse, result ToolResultContent, kind outputKind) (any, error) {
	if r.ScriptValue != nil {
		if failure, ok := model.AsToolResultOutputType[ToolResultOutputContentError](result.Result); ok && kind != scriptStructured {
			return r.ScriptValue, failure.Error
		}
		return r.ScriptValue, nil
	}
	if failure, ok := model.AsToolResultOutputType[ToolResultOutputContentError](result.Result); ok {
		if r.Content != "" {
			return r.Content, failure.Error
		}
		return nil, failure.Error
	}
	if media, ok := model.AsToolResultOutputType[ToolResultOutputContentMedia](result.Result); ok {
		blocks := make([]map[string]string, 0, 1+len(media.AdditionalImages))
		for _, part := range media.Parts() {
			blocks = append(blocks, map[string]string{"type": "image", "data": part.Data, "mimeType": part.MediaType, "note": media.Text})
		}
		if len(blocks) == 1 {
			return blocks[0], nil
		}
		return blocks, nil
	}
	if kind == scriptStructured && json.Valid([]byte(r.Content)) {
		return json.RawMessage(r.Content), nil
	}
	// A host without a result declaration can still return a JSON object or array.
	if kind == scriptUnspecified && result.ToolName != "read" && (strings.HasPrefix(r.Content, "{") || strings.HasPrefix(r.Content, "[")) && json.Valid([]byte(r.Content)) {
		return json.RawMessage(r.Content), nil
	}
	return r.Content, nil
}

type scriptOutputKey struct{}

func (s *CodeMode) execute(ctx context.Context, a *agent, opts AgentStreamCall, parent, code string, catalog []codemode.Tool, tools map[string]AgentTool) (ToolResponse, error) {
	invocation := parent
	run := s.resume
	resumed := run != nil
	if run == nil {
		scriptID, _ := ctx.Value(scriptInvocation{}).(string)
		if scriptID == "" {
			scriptID = id.New("script")
		}
		run = &scriptRun{ID: scriptID}
	} else {
		s.advance()
		parent = run.Journal.ID
		catalog = run.Journal.Tools
	}
	if run.Receipts == nil {
		run.Receipts = make(map[string]ScriptReceipt)
	}
	if run.Posted == nil {
		run.Posted = make(map[string]bool)
	}
	if run.Values == nil {
		run.Values = make(map[string]json.RawMessage)
	}
	ctx = context.WithValue(ctx, scriptInvocation{}, run.ID)
	var mu sync.Mutex
	var failure error
	commit := func() error {
		if failure != nil || s.Save == nil {
			return failure
		}
		if err := s.collectSubagents(); err != nil {
			failure = err
			return err
		}
		run.Children = s.children
		body, err := json.Marshal(run)
		run.Children = nil
		if err == nil {
			err = s.Save(ctx, body)
		}
		failure = err
		return err
	}
	outputs := make(map[string]json.RawMessage, len(catalog))
	for _, item := range catalog {
		outputs[item.Name] = item.OutputSchema
	}
	// Only the runtime goroutine mutates active. Receipts can checkpoint
	// concurrently against the last immutable snapshot of dispatch intent.
	active := run.Journal
	active.Calls = slices.Clone(run.Journal.Calls)
	active.Deliveries = slices.Clone(run.Journal.Deliveries)
	save := func(_ context.Context, j *codemode.Journal) error {
		mu.Lock()
		defer mu.Unlock()
		run.Journal = *j
		run.Journal.Calls = slices.Clone(j.Calls)
		run.Journal.Deliveries = slices.Clone(j.Deliveries)
		for _, c := range j.Calls {
			if c.Status == "ok" || c.Status == "error" {
				delete(run.Values, c.ID)
			}
		}
		return commit()
	}
	call := func(ctx context.Context, key, name string, args json.RawMessage) (any, error) {
		item := ToolCallContent{ToolName: name, ToolCallID: key, Input: string(args), ParentToolCallID: invocation, ScriptID: run.ID}
		mu.Lock()
		if failure != nil {
			mu.Unlock()
			return nil, codemode.ErrUncertain
		}
		if opts.OnToolCall != nil {
			if err := opts.OnToolCall(item); err != nil {
				failure = err
				mu.Unlock()
				return nil, err
			}
		}
		mu.Unlock()
		authorize := func(ctx context.Context, info ToolInfo, c ToolCall) error {
			mu.Lock()
			defer mu.Unlock()
			if opts.AuthorizeTool != nil {
				return opts.AuthorizeTool(ctx, info, c)
			}
			return nil
		}
		var raw ToolResponse
		kind := scriptOutput(outputs[name])
		if kind == scriptUnspecified && name == "shell" {
			kind = scriptStructured
		}
		ctx = context.WithValue(ctx, scriptOutputKey{}, kind)
		result := a.dispatchTool(opts.outputContext(ctx, key), tools, item, authorize, &raw)
		value, err := scriptValue(raw, result, kind)
		// An uncertain call is still running. A concurrent checkpoint must
		// leave it available for reconciliation instead of saving a rejection.
		if errors.Is(err, codemode.ErrUncertain) {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		receipt := ScriptReceipt{ID: key, Name: name, Args: args, Metadata: result.ClientMetadata, Diagnostic: raw.ScriptDiagnostic, Stop: result.StopTurn}
		if err != nil {
			receipt.Error = err.Error()
			receipt.Rejected = true
		}
		if raw.IsError {
			receipt.Error = raw.Content
		}
		switch name {
		case "request_user_input", "request_user_input_async", "reply", "update_plan":
			receipt.Text = raw.Content
		case "shell":
			receipt.Text, _, _ = strings.Cut(raw.Content, "\n")
			receipt.Text += "\n"
		}
		run.Receipts[key] = receipt
		if err == nil || value != nil {
			run.Values[key] = scriptJSON(value)
		}
		if e := commit(); e != nil {
			return nil, codemode.ErrUncertain
		}
		if opts.OnToolResult != nil {
			if e := opts.OnToolResult(result); e != nil {
				failure = e
				return nil, codemode.ErrUncertain
			}
		}
		if result.StopTurn && name == "request_user_input" {
			return nil, codemode.ErrParked
		}
		if result.StopTurn {
			return value, codemode.ErrStop
		}
		return value, err
	}

	recoverCall := func(ctx context.Context, c codemode.Call) (any, error) {
		mu.Lock()
		receipt, found := run.Receipts[c.ID]
		v := run.Values[c.ID]
		mu.Unlock()
		if c.Name == "request_user_input" && found && receipt.Stop {
			if run.Answers[c.ID] == nil || !run.Posted[c.ID] {
				return nil, codemode.ErrParked
			}
			return run.Answers[c.ID], nil
		}
		if found {
			if receipt.Rejected {
				if v != nil {
					return v, errors.New(receipt.Error)
				}
				return nil, errors.New(receipt.Error)
			}
			if receipt.Stop {
				return v, codemode.ErrStop
			}
			if v != nil {
				return v, nil
			}
			if receipt.Error != "" {
				return nil, errors.New(receipt.Error)
			}
		}
		if t := tools[c.Name]; t != nil && (t.Info().Effect == model.EffectRead || strings.HasPrefix(c.Name, "clara__terminal__") || c.Name == "request_user_input" || c.Name == "request_user_input_async") {
			return call(ctx, c.ID, c.Name, c.Args)
		}
		if s.Recover != nil {
			return s.Recover(ctx, model.ToolCall{ID: c.ID, Name: c.Name, Input: string(c.Args)})
		}
		return nil, codemode.ErrUncertain
	}
	limits := ToolLimitsFrom(ctx)
	result, err := codemode.Run(ctx, codemode.Options{ID: parent, Code: code, Tools: catalog, Store: s.Store, Parallel: limits.Parallel, FinalTool: s.FinalTool, Call: call, Recover: recoverCall, Journal: &active, Save: save})
	run.Journal = active
	if result.Store != nil && err == nil {
		if s.Store == nil {
			s.Store = make(map[string]json.RawMessage)
		}
		for key, value := range result.Writes {
			if value == nil {
				delete(s.Store, key)
			} else {
				s.Store[key] = value
			}
		}
	}
	meta := ScriptMetadata{ID: run.ID, Store: s.Store, Complete: true, Resumed: resumed}
	if failure != nil || errors.Is(err, codemode.ErrUncertain) || errors.Is(err, codemode.ErrDiverged) {
		meta.Complete = false
		meta.Blocked = scriptJSON(run)
		s.failure = errors.Join(ErrScriptInterrupted, err, failure)
	}
	text, offsets := result.Text, result.ImageOffsets
	if result.Preview != result.Text && result.MaxOutputTokens != nil && limits.Store != nil {
		ref, saveErr := limits.Store.Put(context.WithoutCancel(ctx), text)
		if saveErr == nil {
			meta.OutputRef, meta.OutputBytes = ref, int64(len(text))
			text = result.Preview + fmt.Sprintf("\n[Full output: tools.read_output({ref:%q,offset:0})]", ref)
			offsets = result.PreviewImageOffsets
		}
	}
	for _, c := range run.Journal.Calls {
		receipt, ok := run.Receipts[c.ID]
		if !ok || run.Posted[c.ID] {
			continue
		}
		meta.Calls = append(meta.Calls, receipt)
		if receipt.Diagnostic != "" && !strings.Contains(text, receipt.Diagnostic) {
			text += "\n" + receipt.Diagnostic
		}
		run.Posted[c.ID] = true
	}
	response := model.NewTextResponse(text)
	switch {
	case errors.Is(err, codemode.ErrParked):
		run.Answers = nil
		meta.Waiting = scriptJSON(run)
		meta.Complete = false
		response.Content += "\nWaiting for a user answer."
		response.StopTurn = true
	case err != nil:
		response.IsError = true
		if result.Error == "" {
			response.Content += "\n" + err.Error()
		}
		response.StopTurn = s.failure != nil
	case result.Stopped:
		response.StopTurn = true
	}
	if len(result.Images) != 0 {
		if err := attachScriptImages(&response, &meta, result.Images, offsets); err != nil {
			return ToolResponse{}, err
		}
	}
	// Keep the original output available to the host even when the model
	// receives only a page. Reuse the immutable copy created for read_output.
	if limits.Store != nil && len(response.Content) > limits.OutputBytes {
		meta.ImageOffsets = pageImageOffsets(response.Content, meta.ImageOffsets, limits.OutputBytes)
		if meta.OutputRef == "" {
			meta.OutputBytes = int64(len(response.Content))
			response = PageToolResult(context.WithoutCancel(ctx), response)
			meta.OutputRef = response.OriginalOutput.Ref
			meta.OutputIncomplete = meta.OutputRef == ""
		}
	}
	return model.WithResponseMetadata(response, meta), nil
}

func attachScriptImages(response *ToolResponse, meta *ScriptMetadata, images []codemode.Image, offsets []int) error {
	segments := model.SplitImageText(response.Content, offsets, len(images))
	var text strings.Builder
	text.Grow(len(response.Content))
	for i, im := range images {
		text.WriteString(segments[i])
		if im.Reference != "" {
			meta.Images = append(meta.Images, im.Reference)
			meta.ImageOffsets = append(meta.ImageOffsets, text.Len())
			continue
		}
		data, err := base64.StdEncoding.DecodeString(im.Data)
		if err != nil {
			return fmt.Errorf("decode script image: %w", err)
		}
		if len(response.Data) == 0 {
			response.Data = data
			response.Type = "image"
			response.MediaType = im.MimeType
		} else {
			response.AdditionalImages = append(response.AdditionalImages, model.FilePart{Data: data, MediaType: im.MimeType})
		}
		if im.Note != "" && !strings.Contains(response.Content, im.Note) {
			if text.Len() > 0 && !strings.HasSuffix(text.String(), "\n") {
				text.WriteByte('\n')
			}
			if len(images) > 1 {
				fmt.Fprintf(&text, "Image %d: ", i+1)
			}
			text.WriteString(im.Note)
			if next := segments[i+1]; next != "" && !strings.HasPrefix(next, "\n") {
				text.WriteByte('\n')
			}
		}
		response.ImageOffsets = append(response.ImageOffsets, text.Len())
		meta.InlineIndices = append(meta.InlineIndices, i)
		meta.ImageOffsets = append(meta.ImageOffsets, text.Len())
	}
	text.WriteString(segments[len(images)])
	response.Content = text.String()
	if len(meta.Images) == 0 {
		meta.InlineIndices, meta.ImageOffsets = nil, nil
	}
	return nil
}

// NestedMessages is for host observers. Nested calls never enter provider history.
func NestedMessages(messages []Message) []Message {
	var out []Message
	for _, msg := range messages {
		out = append(out, msg)
		for _, p := range msg.Content {
			part, ok := model.AsMessagePart[ToolResultPart](p)
			if !ok || !strings.Contains(part.ClientMetadata, "script_calls") {
				continue
			}
			for _, c := range ScriptDetails(part.ClientMetadata).Calls {
				call := model.ToolCallPart{ToolCallID: c.ID, ToolName: c.Name, Input: string(c.Args)}
				result := model.ToolResultPart{ToolCallID: c.ID, ClientMetadata: c.Metadata, Output: ToolResultOutputContentText{Text: c.Text}}
				if c.Error != "" {
					result.Output = ToolResultOutputContentError{Error: errors.New(c.Error)}
				}
				out = append(out, Message{Role: MessageRoleAssistant, Content: []model.MessagePart{call}}, Message{Role: MessageRoleTool, Content: []model.MessagePart{result}})
			}
		}
	}
	return out
}
