package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"clara-cloud/ent"
	"clara-cloud/ent/conversation"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-code/pkg/core"
	"clara-code/pkg/core/prompt"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
	"clara-code/pkg/util/localtime"
)

type agentRole string

const (
	codingRole     agentRole = "coding"
	residentRole   agentRole = "resident"
	researcherRole agentRole = "researcher"
)

var truncatedSourceNotice = prompts.MustRender("truncated-source", nil)

type requestPrompt struct {
	base              string
	fragments         []prompt.Fragment
	live              []prompt.Fragment
	tools             []tool.Tool
	startCompaction   func(context.Context) error
	memory            []memoryChange
	messageReferences func(context.Context, []model.Message) (modelMessageReferences, error)
}

type contextCompactionModel struct {
	model.LanguageModel
	start func(context.Context) error
}

func (m contextCompactionModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if m.start != nil {
		if err := m.start(ctx); err != nil {
			return nil, err
		}
	}
	// Older Clara Code versions supply the summary instructions as a system message.
	if len(call.Prompt) > 0 && call.Prompt[0].Role == model.MessageRoleSystem {
		call.Prompt = slices.Clone(call.Prompt)
		call.Prompt[0].Role = model.MessageRoleDeveloper
	}
	// Let the relay apply the selected model's output limit.
	call.MaxOutputTokens = nil
	return m.LanguageModel.Generate(ctx, call)
}

func developerPolicy(kind, text string) prompt.Fragment {
	return prompt.Fragment{Kind: kind, Source: "clara-cloud", Lifecycle: "window", Role: model.MessageRoleDeveloper,
		Text: "<" + kind + ">\n" + text + "\n</" + kind + ">"}
}

func requestContext(kind, source, scope, text string) prompt.Fragment {
	return prompt.Fragment{Kind: kind, Source: source, Scope: scope, Lifecycle: "step", Role: model.MessageRoleUser, Text: text}
}

func (s *Service) modelPrompt(ctx context.Context, j job, role agentRole, cwd string, tools []tool.Tool, tasks *tool.TaskScope) (requestPrompt, error) {
	root := workspaceRoot(j.project)
	cwd = agentfs.WorkspaceCwd(cwd, root)
	restricted := root != ""
	fragments, err := s.accountPromptContext(ctx, j, cwd)
	if err != nil {
		return requestPrompt{}, err
	}
	var live []prompt.Fragment
	if role != researcherRole {
		catalog, shared, err := s.promptSkills(ctx, j.account)
		if err != nil {
			return requestPrompt{}, err
		}
		if catalog.Text != "" {
			fragments = append(fragments, catalog)
		}
		if shared.Text != "" {
			live = append(live, shared)
		}
		fragments, err = s.appendRunContext(ctx, j, role, tasks, fragments)
		if err != nil {
			return requestPrompt{}, err
		}
	}
	if role == residentRole {
		memory, err := s.agentTickMemory(ctx, j.account)
		if err != nil {
			return requestPrompt{}, err
		}
		if memory != "" {
			text, err := prompts.Render("tick-organization-memory", promptJSON(memory))
			if err != nil {
				return requestPrompt{}, err
			}
			live = append(live, requestContext("tick_organization_memory", "agent tick", "account", text))
		}
	}
	mode, access := prompt.Execute, "account_workspace"
	if restricted {
		access = "project_workspace"
	}
	if role == codingRole && j.inPlanMode() {
		mode = prompt.Plan
	}
	if mode == prompt.Plan || role == researcherRole {
		access = "read_only"
	}
	roots := []string{"local:///mnt/space", "local:///mnt/AGENTS.md", "local:///mnt/skills", "local:///mnt/stickers", "local://" + agentfs.SharedRoot, "local://" + agentfs.SharedSkillsRoot}
	if s.Knowledge != nil {
		roots = append(roots, "local://"+agentfs.WikiRoot)
	}
	if j.project != nil && j.project.ID != "" {
		roots = append(roots, "local://"+agentfs.ProjectInstructionsRoot)
	}
	if j.memoryAllowed() {
		roots = append(roots, "local://"+agentfs.MemoryPath, "local://"+agentfs.IndexRoot)
	}
	remote := role != researcherRole && j.remoteWorkspaceAllowed()
	hasDevices := false
	if remote {
		listAliases := s.Devices.EnabledAliases
		if mode == prompt.Plan {
			listAliases = s.Devices.EnabledPinnedAliases
		}
		aliases, err := listAliases(ctx, j.account)
		if err != nil {
			return requestPrompt{}, err
		}
		for _, alias := range aliases {
			roots = append(roots, "sftp://"+alias+"/")
		}
		hasDevices = len(aliases) > 0
		if hasDevices && mode == prompt.Execute {
			access += "_and_authorized_devices"
		}
	}
	command := promptToolDescription(tools, "exec_command")
	var shell string
	if command != "" {
		shell, err = prompts.Render("workspace-shell", struct {
			ProjectWorkspace bool
			HasDevices       bool
		}{ProjectWorkspace: restricted, HasDevices: hasDevices})
		if err != nil {
			return requestPrompt{}, err
		}
	}
	at := time.Now()
	fragments = append(fragments, (prompt.Environment{Cwd: cwd, Shell: shell, CurrentDate: at.Format(time.DateOnly),
		Timezone: localtime.Zone(at), WorkspaceRoots: roots, FileSystemAccess: access}).Fragments()...)
	if s.Calendar != nil && promptToolDescription(tools, calendarListToolName) != "" {
		settings, err := s.Calendar.GetSettings(ctx, j.account)
		if err != nil {
			return requestPrompt{}, err
		}
		policy, err := prompts.Render("calendar-policy", settings)
		if err != nil {
			return requestPrompt{}, err
		}
		fragments = append(fragments, developerPolicy("calendar_instructions", policy))
	}
	result, err := assemblePrompt(role, mode, command, tools, fragments, restricted, j.project != nil && j.project.ID != "", j.memoryAllowed(), remote)
	if err != nil {
		return requestPrompt{}, err
	}
	if role == residentRole {
		name, err := s.DB.Conversation.Query().Where(conversation.IDEQ(j.conversation),
			conversation.AccountIDEQ(j.account), conversation.KindEQ(conversation.KindClara)).Select(conversation.FieldTitle).String(ctx)
		if err != nil {
			return requestPrompt{}, err
		}
		identity, err := prompts.Render("personal-agent-identity", promptJSON(name))
		if err != nil {
			return requestPrompt{}, err
		}
		result.base += "\n\n" + identity
	}
	result.live = live
	result.messageReferences = func(ctx context.Context, history []model.Message) (modelMessageReferences, error) {
		return s.modelMessageReferences(ctx, j, history)
	}
	return result, nil
}

func promptToolDescription(tools []tool.Tool, name string) string {
	for _, item := range tools {
		if info := item.Info(); info.Name == name {
			return info.Description
		}
	}
	return ""
}

func assemblePrompt(role agentRole, mode prompt.Mode, command string, tools []tool.Tool, fragments []prompt.Fragment, restricted, project, memory, remote bool) (requestPrompt, error) {
	data := struct {
		Mode              prompt.Mode
		Resident, Plan    bool
		Remote            bool
		ReadOnly, CanCopy bool
		ProjectWorkspace  bool
		Project, Memory   bool
		Command, Pwd      string
	}{
		Mode: mode, Resident: role == residentRole, Plan: mode == prompt.Plan, Remote: remote,
		ReadOnly: mode == prompt.Plan || role == researcherRole, CanCopy: promptToolDescription(tools, "copy") != "",
		ProjectWorkspace: restricted, Project: project, Memory: memory,
		Command: command, Pwd: promptToolDescription(tools, "pwd"),
	}
	paths, err := prompts.Render("workspace-paths", data)
	if err != nil {
		return requestPrompt{}, err
	}
	params := &prompt.Parameters{Paths: paths, ExamplePath: "local:///mnt/space/main.go", ExampleHeader: "/mnt/space/main.go"}
	if data.Resident {
		files := agentfs.Files{RemoteAllowed: true}
		header, _ := files.ResolvePath(params.ExamplePath)
		params.ExampleHeader = header.String()
	}
	overrides := map[string]string{}
	if data.Resident {
		overrides["base"], err = prompts.Render("resident-base", nil)
		if err != nil {
			return requestPrompt{}, err
		}
		overrides["coding"] = ""
		overrides["goal"] = ""
	}
	if data.Plan {
		overrides["plan"], err = prompts.Render("web-plan", nil)
		if err != nil {
			return requestPrompt{}, err
		}
	}
	if role != researcherRole && !data.Plan {
		overrides["tasks"], err = prompts.Render("framework-child-tasks", prompt.Default("tasks"))
		if err != nil {
			return requestPrompt{}, err
		}
	}
	config := prompt.Config{Mode: mode, Role: string(role), Tools: tools, Overrides: overrides, Parameters: params}
	base, _ := prompt.Instructions(config)
	roleTemplate := "coding-agent-role"
	switch role {
	case residentRole:
		roleTemplate = "resident-messaging"
	case researcherRole:
		researcher, err := prompts.Render("researcher-system", nil)
		if err != nil {
			return requestPrompt{}, err
		}
		base += "\n\n" + researcher
		roleTemplate = "researcher-agent-role"
	}
	type policyTemplate struct {
		kind, name string
	}
	selected := []policyTemplate{
		{"permissions_instructions", "workspace-permissions"},
		{"agent_role", roleTemplate},
		{"context_instructions", "context-instructions"},
	}
	if role == codingRole {
		selected = append(selected, policyTemplate{"collaboration_mode", "collaboration-mode"})
	}
	if command != "" {
		selected = append(selected, policyTemplate{"tool_workflow", "tool-workflow"})
	}
	if role != researcherRole {
		selected = append(selected, policyTemplate{"message_history", "message-history"}, policyTemplate{"communication_style", "emoji-policy"})
	}
	if promptToolDescription(tools, faceExpressionToolName) != "" {
		selected = append(selected, policyTemplate{"face_expression", "face-expression-policy"})
	}
	if data.Memory {
		selected = append(selected, policyTemplate{"account_memory", "account-memory"})
	}
	policies := make([]prompt.Fragment, 0, len(selected))
	for _, selection := range selected {
		text, err := prompts.Render(selection.name, data)
		if err != nil {
			return requestPrompt{}, err
		}
		policies = append(policies, developerPolicy(selection.kind, text))
	}
	return requestPrompt{base: base, fragments: append(append(policies, prompt.Policy(config)...), fragments...), tools: tools}, nil
}

func (s *Service) accountPromptContext(ctx context.Context, j job, cwd string) ([]prompt.Fragment, error) {
	var fragments []prompt.Fragment
	root := workspaceRoot(j.project)
	body, err := s.workspaceNamespace(j).Read(ctx, agentfs.InstructionsPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if text := promptFile(body); text != "" {
		fragments = append(fragments, requestContext("workspace_instructions", "local://"+agentfs.InstructionsPath, "local:///mnt", text))
	}
	if j.project != nil && j.project.ID != "" {
		body, err := s.Blobs.Scope(blob.ProjectInstructions).Read(ctx, j.account, blob.ProjectInstructionsFile(j.project.ID))
		if err != nil {
			return nil, err
		}
		if text := promptFile(body); text != "" {
			fragments = append(fragments, requestContext("workspace_instructions", "local://"+agentfs.ProjectInstructionsPath, j.project.Title, text))
		}
	}
	space := agentfs.SpaceRoot
	target, err := agentfs.ResolveWorkspace(cwd, "", root)
	if err == nil && target.Scheme == "local" && strings.HasPrefix(target.Path, space+"/") {
		space = target.Path
	}
	files := agentfs.Files{Store: s.Blobs, Account: j.account, LocalRoot: root, Cwd: "local:///mnt/space", WorkspaceOptions: j.workspaceOptions()}
	rules, err := corefs.InstructionsFrom(ctx, files, corefs.Path(agentfs.SpaceRoot), corefs.Path(space))
	if err != nil {
		return nil, err
	}
	if rules != "" {
		fragments = append(fragments, requestContext("workspace_instructions", "local://"+space, "local://"+agentfs.SpaceRoot, rules))
	}
	return fragments, nil
}

func promptFile(body []byte) string {
	const limit = 64 << 10
	if len(body) <= limit {
		return string(body)
	}
	end := limit
	for end > 0 && !utf8.RuneStart(body[end]) {
		end--
	}
	return string(body[:end]) + "\n" + truncatedSourceNotice
}

type skillCatalogItem struct{ Name, Path string }

func (s *Service) promptSkills(ctx context.Context, account string) (prompt.Fragment, prompt.Fragment, error) {
	root := agentfs.SkillsRoot
	store := s.Blobs.Scope(blob.Skills)
	entries, err := store.List(ctx, account, "/")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return prompt.Fragment{}, prompt.Fragment{}, err
	}
	var catalog []skillCatalogItem
	for _, item := range entries {
		if !item.Mode.IsDir() {
			continue
		}
		name := path.Base(item.Path)
		source := path.Join(item.Path, "SKILL.md")
		info, err := store.Stat(ctx, account, source)
		if errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode.IsDir() {
			continue
		}
		if err != nil {
			return prompt.Fragment{}, prompt.Fragment{}, err
		}
		catalog = append(catalog, skillCatalogItem{Name: name, Path: root + source})
	}
	private, err := skillCatalogFragment("skills", root, catalog)
	if err != nil {
		return prompt.Fragment{}, prompt.Fragment{}, err
	}
	roots, err := s.Blobs.SharedSkillRoots(ctx, account)
	if err != nil {
		return prompt.Fragment{}, prompt.Fragment{}, err
	}
	var catalogShared []skillCatalogItem
	for _, shared := range roots {
		info, err := s.Blobs.SharedSkillStat(ctx, account, path.Base(shared.Virtual), "/SKILL.md")
		if errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode.IsDir() {
			continue
		}
		if err != nil {
			return prompt.Fragment{}, prompt.Fragment{}, err
		}
		name, _ := info.Meta["title"].(string)
		if name == "" {
			name = shared.Name
			if name == "" {
				name = path.Base(shared.Virtual)
			}
		}
		catalogShared = append(catalogShared, skillCatalogItem{Name: name, Path: path.Join(shared.Virtual, "SKILL.md")})
	}
	shared, err := skillCatalogFragment("shared_skills", agentfs.SharedSkillsRoot, catalogShared)
	return private, shared, err
}

func skillCatalogFragment(kind, root string, catalog []skillCatalogItem) (prompt.Fragment, error) {
	if len(catalog) == 0 {
		return prompt.Fragment{}, nil
	}
	text, err := prompts.Render("skill-catalog", catalog)
	if err != nil {
		return prompt.Fragment{}, err
	}
	return requestContext(kind, "local://"+root, "local:///mnt", text+"\n"), nil
}

func (s *Service) appendRunContext(ctx context.Context, j job, role agentRole, tasks *tool.TaskScope, fragments []prompt.Fragment) ([]prompt.Fragment, error) {
	plan, err := (persistentPlan{s: s, j: j}).GetPlan(ctx)
	if err != nil {
		return nil, err
	}
	if len(plan.Steps) > 0 {
		fragments = append(fragments, requestContext("plan", "agent runtime", "", promptJSON(plan)))
	}
	if role == codingRole {
		goal, err := s.Goal(ctx, j.account, j.conversation)
		if err != nil && !ent.IsNotFound(err) {
			return nil, err
		}
		if goal.State == "active" || goal.State == "paused" {
			fragments = append(fragments, requestContext("goal", "agent runtime", "", promptJSON(goal)))
		}
	}
	if role == residentRole {
		findings, err := s.agentTickFindings(ctx, j.account)
		if err != nil {
			return nil, err
		}
		if len(findings) != 0 {
			text, err := prompts.Render("tick-committed-findings", promptJSON(boundedTickFindings(findings)))
			if err != nil {
				return nil, err
			}
			fragments = append(fragments, requestContext("tick_findings", "agent tick", "", text))
		}
	}
	if tasks != nil {
		items, err := tasks.List(ctx)
		if err != nil {
			return nil, err
		}
		if len(items) > 0 {
			for i := range items {
				items[i].Result, items[i].Error = "", ""
			}
			fragments = append(fragments, requestContext("tasks", "agent runtime", "", promptJSON(items)))
		}
	}
	return fragments, nil
}

func promptJSON(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func (p requestPrompt) prepare(ctx context.Context, language model.LanguageModel, history []model.Message, raw json.RawMessage, forceCompact bool) (core.PrepareStepResult, error) {
	window, _ := prompt.LoadWindow(raw)
	request, next, err := p.prepareWindow(history, window)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	var refs modelMessageReferences
	if p.messageReferences != nil {
		refs, err = p.messageReferences(ctx, history)
		if err != nil {
			return core.PrepareStepResult{}, err
		}
	}
	project := func(messages []model.Message) []model.Message {
		return refs.project(withoutLegacyFinishCalls(messages))
	}
	request = project(request)
	compact := modelCompactor(language)
	compact.Force = forceCompact
	if p.startCompaction != nil && language != nil {
		compact.Model = contextCompactionModel{LanguageModel: language, start: p.startCompaction}
	}
	compact.Transcript = func(history []model.Message) ([]model.Message, error) {
		messages, err := withoutWindowMemory(next).Prefix(history)
		return project(messages), err
	}
	compact.Assemble = func([]model.Message) ([]model.Message, error) {
		return p.withLive(slices.Clone(request)), nil
	}
	var compactedRequest []model.Message
	var compactedWindow prompt.Window
	compact.AssembleCompacted = func(candidate []model.Message, anchors []int) ([]model.Message, error) {
		messages, window, err := p.prepareCompactedWindow(candidate, anchors, next)
		compactedRequest, compactedWindow = project(messages), window
		return p.withLive(compactedRequest), err
	}
	compacted, err := compact.Fit(ctx, language, "", history, p.tools)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	if compacted != nil {
		request, next = compactedRequest, compactedWindow
	}
	state, err := next.Marshal()
	return core.PrepareStepResult{Messages: p.withLive(request), Tools: p.tools, History: compacted, ContextState: state}, err
}

// withoutLegacyFinishCalls projects history for model requests without changing
// the transcript or the window positions used for checkpoints and inspection.
func withoutLegacyFinishCalls(messages []model.Message) []model.Message {
	var projected []model.Message
	var pending map[string]struct{}
	for index, message := range messages {
		if message.Role == model.MessageRoleAssistant || message.Role == model.MessageRoleUser {
			clear(pending)
		}
		var content []model.MessagePart
		for position, part := range message.Content {
			remove := false
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !call.ProviderExecuted {
				remove = call.ToolName == finishSilentlyToolName
				if remove && call.ToolCallID != "" {
					if pending == nil {
						pending = make(map[string]struct{})
					}
					pending[call.ToolCallID] = struct{}{}
				} else {
					delete(pending, call.ToolCallID)
				}
			} else if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok && !result.ProviderExecuted {
				_, remove = pending[result.ToolCallID]
				delete(pending, result.ToolCallID)
			}
			if remove && content == nil {
				content = make([]model.MessagePart, 0, len(message.Content)-1)
				content = append(content, message.Content[:position]...)
			}
			if !remove && content != nil {
				content = append(content, part)
			}
		}
		if content != nil {
			if projected == nil {
				projected = make([]model.Message, 0, len(messages))
				projected = append(projected, messages[:index]...)
			}
			if len(content) == 0 {
				continue
			}
			message.Content = content
		}
		if projected != nil {
			projected = append(projected, message)
		}
	}
	if projected == nil {
		return messages
	}
	return projected
}

func (p requestPrompt) withBase(request []model.Message) []model.Message {
	if p.base == "" {
		return request
	}
	if len(request) > 0 && request[0].Role == model.MessageRoleDeveloper &&
		request[0].Metadata != nil && request[0].Metadata.Kind == "context" {
		var text strings.Builder
		text.WriteString(p.base)
		for _, part := range request[0].Content {
			policy, _ := model.AsMessagePart[model.TextPart](part)
			text.WriteString("\n\n")
			text.WriteString(policy.Text)
		}
		request[0].Content = []model.MessagePart{model.TextPart{Text: text.String()}}
		return request
	}
	message := model.NewDeveloperMessage(p.base)
	message.Metadata = &model.MessageMetadata{Kind: "context"}
	return append([]model.Message{message}, request...)
}

func (p requestPrompt) withLive(request []model.Message) []model.Message {
	for _, fragment := range p.live {
		message := model.NewUserMessage(fragment.Text)
		message.Metadata = &model.MessageMetadata{Kind: "context"}
		request = append(request, message)
	}
	return request
}

func samePromptCapabilities(previous, current []prompt.Fragment) bool {
	contextOnly := func(f prompt.Fragment) bool {
		return f.Role != model.MessageRoleDeveloper && (f.Kind != "environment" || f.Source != "filesystem")
	}
	return slices.Equal(slices.DeleteFunc(slices.Clone(previous), contextOnly), slices.DeleteFunc(slices.Clone(current), contextOnly))
}

func removeLegacyPrompt(messages []model.Message) []model.Message {
	return slices.DeleteFunc(messages, legacyPromptMessage)
}

func legacyPromptMessage(message model.Message) bool {
	return message.Role == model.MessageRoleSystem || message.Role == model.MessageRoleDeveloper ||
		message.Metadata != nil && message.Metadata.Kind == "context"
}

func (state *checkpoint) discardLegacyPrompt() {
	if state.Rewrite != nil {
		for _, message := range state.History[:max(0, min(state.Rewrite.Prefix, len(state.History)))] {
			if legacyPromptMessage(message) {
				state.Rewrite.Prefix--
			}
		}
		state.Rewrite.History = removeLegacyPrompt(state.Rewrite.History)
	}
	before := len(state.History)
	state.History = removeLegacyPrompt(state.History)
	if len(state.History) != before {
		state.PromptWindow = nil
	}
}
