package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"clara/internal/accounttimezone"
	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/entstore"
	"clara/internal/relay"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

type agentRole string

const (
	codingRole     agentRole = "coding"
	residentRole   agentRole = "resident"
	researcherRole agentRole = "researcher"
	generalRole    agentRole = "general"
	verifierRole   agentRole = "verifier"
	pdfRole        agentRole = "pdf"
)

func (r agentRole) subagent() bool {
	return r == researcherRole || r == pdfRole || r == generalRole || r == verifierRole || r == "explorer" || r == "reviewer"
}

type requestPrompt struct {
	rewrite                  *contextRewrite
	projectMedia             func([]model.Message) ([]model.Message, error)
	base                     string
	fragments                []prompt.Fragment
	inputs                   []prompt.InputSnapshot
	resident                 bool
	ssh                      bool
	noMemory                 bool
	privateImage             bool
	conversation, approvedID string
	tools                    []tool.Tool
	startCompaction          func(context.Context) error
	onCompaction             func(bool)
	compactionRetry          func(context.Context, int, *core.ProviderError, time.Duration)
	pendingInputs            int
	memory                   []memoryChange
	timezone                 *time.Location
	messageReferences        func(context.Context, []model.Message) (modelMessageReferences, error)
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

func liveFragment(fragment prompt.Fragment) prompt.Fragment {
	fragment.Lifecycle = "live"
	return fragment
}

func inputFragment(f prompt.Fragment) bool {
	return f.Kind == "workspace_instructions" || f.Kind == "skills" && f.Role == model.MessageRoleUser ||
		f.Kind == "environment" && (f.Source == "current_date" || f.Source == "timezone")
}

func (s *Service) captureInputContext(ctx context.Context, j job, cwd string, at int, withSkills bool) (prompt.InputSnapshot, *time.Location, error) {
	var input prompt.InputSnapshot
	zone, err := accounttimezone.Read(ctx, s.DB.Client, j.account)
	if err != nil {
		return input, nil, err
	}
	input.At, input.Role = at, model.MessageRoleUser
	input.Kinds = []string{"workspace_instructions", "skills"}
	input.Fragments, err = s.accountPromptContext(ctx, j, agentfs.WorkspaceCwd(cwd, workspaceRoot(j.project)))
	if err != nil {
		return input, nil, err
	}
	if withSkills && j.personalizationAllowed() {
		owned, err := s.promptSkillCatalog(ctx, j.account, false)
		if err != nil {
			return input, nil, err
		}
		if owned.Text != "" {
			input.Fragments = append(input.Fragments, owned)
		}
	}
	clock := prompt.Environment{CurrentDate: time.Now().In(zone).Format(time.DateOnly), Timezone: zone.String()}
	input.Fragments = append(input.Fragments, clock.Fragments()...)
	for i := range input.Fragments {
		input.Fragments[i].Lifecycle = "input"
	}
	return input, zone, nil
}

func (s *Service) modelPrompt(ctx context.Context, j job, role agentRole, cwd string, tools []tool.Tool, tasks *tool.TaskScope, previous ...[]prompt.Fragment) (requestPrompt, error) {
	root := workspaceRoot(j.project)
	cwd = agentfs.WorkspaceCwd(cwd, root)
	restricted := root != ""
	var fragments []prompt.Fragment
	var err error
	var zone *time.Location
	if len(previous) > 0 {
		for _, f := range previous[0] {
			if !inputFragment(f) {
				continue
			}
			fragments = append(fragments, f)
			if f.Kind == "environment" && f.Source == "timezone" {
				zone, _ = accounttimezone.Load(f.Text)
			}
		}
	}
	if zone == nil {
		input, currentZone, err := s.captureInputContext(ctx, j, cwd, 0, !role.subagent())
		if err != nil {
			return requestPrompt{}, err
		}
		fragments, zone = input.Fragments, currentZone
	}
	if !role.subagent() && j.personalizationAllowed() {
		shared, err := s.promptSkillCatalog(ctx, j.account, true)
		if err != nil {
			return requestPrompt{}, err
		}
		if shared.Text != "" {
			fragments = append(fragments, liveFragment(shared))
		}
	}
	if !role.subagent() {
		fragments, err = s.appendRunContext(ctx, j, role, tasks, fragments)
		if err != nil {
			return requestPrompt{}, err
		}
	}
	mode, access := prompt.Execute, "account_workspace"
	if restricted {
		access = "project_workspace"
	}
	if j.inPlanMode() {
		mode = prompt.Plan
	}
	if role.subagent() && role != generalRole && mode != prompt.Plan {
		access = "read_only"
	}
	roots := []string{"local://" + agentfs.SpaceRoot}
	if j.personalizationAllowed() {
		roots = append(roots, "local://"+agentfs.InstructionsPath)
	}
	roots = append(roots,
		"local://"+agentfs.SkillPacksRoot, "local://"+agentfs.StickerPacksRoot, "local://"+agentfs.SharedRoot,
	)
	if s.Knowledge != nil {
		roots = append(roots, "local://"+agentfs.WikiRoot)
	}
	if j.project != nil && j.project.ID != "" {
		roots = append(roots, "local://"+agentfs.ProjectInstructionsRoot)
	}
	if !j.temporary {
		roots = append(roots, "local://"+agentfs.MemoryPath, "local://"+agentfs.IndexRoot)
	}
	remote := (!role.subagent() || role == generalRole || role == verifierRole || mode == prompt.Plan) && j.remoteWorkspaceAllowed()
	ssh := remote && s.Devices.SSHEnabled()
	hasDevices := false
	if ssh {
		aliases, err := s.Devices.EnabledAliases(ctx, j.account)
		if err != nil {
			return requestPrompt{}, err
		}
		for _, alias := range aliases {
			roots = append(roots, "sftp://"+alias+"/")
		}
		hasDevices = len(aliases) > 0
	}
	if remote {
		desktops, err := s.Devices.Desktops(ctx, j.account)
		if err != nil {
			return requestPrompt{}, err
		}
		for _, d := range desktops {
			if !d.Enabled || !d.Online {
				continue
			}
			hasDevices = true
			target := agentfs.Target{Scheme: "device", Alias: d.ID, Path: "/"}
			roots = append(roots, target.String())
			target.Path = d.Home
			description := fmt.Sprintf("Device %q (%s, %s) home %s", d.Name, d.Platform, d.Shell, target.String())
			fragment := liveFragment(developerPolicy("connected_device", description))
			fragment.Scope = d.ID
			fragments = append(fragments, fragment)
		}
		if hasDevices {
			access += "_and_authorized_devices"
		}
	}
	command := promptToolDescription(tools, "exec_command")
	var shell string
	if command != "" {
		// Journal command availability separately so tool definitions stay stable.
		commands, err := prompts.Render("local-commands", s.FFmpegEnabled)
		if err != nil {
			return requestPrompt{}, err
		}
		fragments = append(fragments, developerPolicy("local_commands", commands))
		shell, err = prompts.Render("workspace-shell", struct {
			ProjectWorkspace bool
			HasDevices       bool
		}{ProjectWorkspace: restricted, HasDevices: hasDevices})
		if err != nil {
			return requestPrompt{}, err
		}
	}
	if !ssh && agentfs.IsSSHWorkspace(cwd) {
		// Keep the real cwd for tool resolution until an explicit directory change.
		cwd = agentfs.ErrWorkspaceUnavailable.Error()
	}
	environment := prompt.Environment{Cwd: cwd, Shell: shell, WorkspaceRoots: roots, FileSystemAccess: access}
	fragments = append(fragments, environment.Fragments()...)
	if s.Calendar != nil && promptToolDescription(tools, calendarListToolName) != "" {
		policy, err := prompts.Render("calendar-policy", nil)
		if err != nil {
			return requestPrompt{}, err
		}
		fragments = append(fragments, developerPolicy("calendar_instructions", policy))
	}
	result, err := assemblePrompt(j, role, mode, command, tools, fragments, remote, ssh)
	if err != nil {
		return requestPrompt{}, err
	}
	identity, err := s.promptIdentity(ctx, j, role)
	if err != nil {
		return requestPrompt{}, err
	}
	if identity != "" {
		result.fragments = append(result.fragments, liveFragment(developerPolicy("agent_identity", identity)))
	}
	result.resident = role == residentRole
	result.noMemory = !j.importantMemoryAllowed()
	result.conversation, result.approvedID = j.conversation, j.planID
	result.timezone = zone
	result.messageReferences = func(ctx context.Context, history []model.Message) (modelMessageReferences, error) {
		return s.modelMessageReferences(ctx, j, history)
	}
	return result, nil
}

func (s *Service) promptIdentity(ctx context.Context, j job, role agentRole) (string, error) {
	if role.subagent() {
		return "", nil
	}
	var data struct{ AgentName, Account string }
	if role == residentRole {
		name, err := s.DB.Conversation.Query().Where(conversation.IDEQ(j.conversation),
			conversation.AccountIDEQ(j.account), conversation.KindEQ(conversation.KindClara)).Select(conversation.FieldTitle).String(ctx)
		if err != nil {
			return "", err
		}
		data.AgentName = promptJSON(name)
	}
	if j.personalizationAllowed() {
		profile, err := s.DB.AccountProfile(ctx, j.account)
		if err != nil {
			return "", err
		}
		name := entstore.EffectiveDisplayName(profile.DisplayName, profile.Email)
		if name != "" || profile.Email != "" {
			data.Account = promptJSON(struct {
				Name  string `json:"name,omitempty"`
				Email string `json:"email,omitempty"`
			}{Name: name, Email: profile.Email})
		}
	}
	if data.AgentName == "" && data.Account == "" {
		return "", nil
	}
	return prompts.Render("agent-identity", data)
}

func promptToolDescription(tools []tool.Tool, name string) string {
	for _, item := range tools {
		if info := item.Info(); info.Name == name {
			return info.Description
		}
	}
	return ""
}

func assemblePrompt(j job, role agentRole, mode prompt.Mode, command string, tools []tool.Tool, fragments []prompt.Fragment, remote, ssh bool) (requestPrompt, error) {
	data := struct {
		Resident          bool
		Remote, SSH       bool
		ReadOnly, CanCopy bool
		ProjectWorkspace  bool
		Project           bool
		Personalized      bool
		MemoryFiles       bool
		Command, Pwd      string
	}{
		Resident: role == residentRole, Remote: remote, SSH: ssh,
		ReadOnly: role.subagent() && role != generalRole && mode != prompt.Plan, CanCopy: promptToolDescription(tools, "copy") != "",
		ProjectWorkspace: workspaceRoot(j.project) != "", Project: j.project != nil && j.project.ID != "",
		Personalized: j.personalizationAllowed(), MemoryFiles: !j.temporary,
		Command: command, Pwd: promptToolDescription(tools, "pwd"),
	}
	paths, err := prompts.Render("workspace-paths", data)
	if err != nil {
		return requestPrompt{}, err
	}
	params := &prompt.Parameters{PlanInterface: "chat interface", OmitSSH: !ssh, Paths: paths, ExamplePath: "local:///mnt/space/main.go", ExampleHeader: "/mnt/space/main.go"}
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
		mode = ""
		overrides["coding"] = ""
		overrides["goal"] = ""
	}
	if !role.subagent() {
		overrides["tasks"], err = prompts.Render("framework-child-tasks", struct {
			Default  string
			PDF, OCR bool
		}{Default: prompt.Default("tasks"), PDF: promptToolDescription(tools, pdfReadToolName) != "", OCR: promptToolDescription(tools, documentToolName) != ""})
		if err != nil {
			return requestPrompt{}, err
		}
	}
	config := prompt.Config{RuntimeMode: j.runtimeMode, Mode: mode, Role: string(role), Subagent: role.subagent(), Approved: role == codingRole && j.planID != "",
		Tools: tools, Overrides: overrides, Parameters: params}
	base, _ := prompt.Instructions(config)
	roleTemplate := "coding-agent-role"
	switch role {
	case residentRole:
		roleTemplate = "resident-messaging"
	case pdfRole:
		roleTemplate = "pdf-agent-role"
	case generalRole:
		roleTemplate = "worker-agent-role"
	case researcherRole, verifierRole, "explorer", "reviewer":
		researcher, err := prompts.Render("researcher-system", data)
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
		selected = append(selected, policyTemplate{"interactive_replies", "interactive-replies"})
	}
	if command != "" {
		selected = append(selected, policyTemplate{"tool_workflow", "tool-workflow"})
	}
	if !role.subagent() {
		selected = append(selected, policyTemplate{"message_history", "message-history"}, policyTemplate{"communication_style", "emoji-policy"})
	}
	if promptToolDescription(tools, faceExpressionToolName) != "" {
		selected = append(selected, policyTemplate{"face_expression", "face-expression-policy"})
	}
	if j.importantMemoryAllowed() {
		selected = append(selected, policyTemplate{"account_memory", "account-memory"})
	}
	if mode != prompt.Plan && !role.subagent() {
		selected = append(selected, policyTemplate{"workspace_updates", "workspace-updates"})
		if j.importantMemoryAllowed() && data.MemoryFiles {
			selected = append(selected, policyTemplate{"memory_updates", "memory-updates"})
		}
	}
	policies := make([]prompt.Fragment, 0, len(selected))
	for _, selection := range selected {
		text, err := prompts.Render(selection.name, data)
		if err != nil {
			return requestPrompt{}, err
		}
		policies = append(policies, developerPolicy(selection.kind, text))
	}
	return requestPrompt{base: base, fragments: append(append(policies, prompt.Policy(config)...), fragments...), tools: tools, ssh: ssh}, nil
}

func (s *Service) accountPromptContext(ctx context.Context, j job, cwd string) ([]prompt.Fragment, error) {
	var fragments []prompt.Fragment
	root := workspaceRoot(j.project)
	body, err := s.workspaceNamespace(j).Read(ctx, agentfs.InstructionsPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if len(body) != 0 {
		fragments = append(fragments, requestContext("workspace_instructions", "local://"+agentfs.InstructionsPath, "local:///mnt", string(body)))
	}
	if j.project != nil && j.project.ID != "" {
		body, err := s.Blobs.Scope(blob.ProjectInstructions).Read(ctx, j.account, blob.ProjectInstructionsFile(j.project.ID))
		if err != nil {
			return nil, err
		}
		if len(body) != 0 {
			fragments = append(fragments, requestContext("workspace_instructions", "local://"+agentfs.ProjectInstructionsPath, j.project.Title, string(body)))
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

func (s *Service) promptSkillCatalog(ctx context.Context, account string, shared bool) (prompt.Fragment, error) {
	kind, root, discover := "skills", agentfs.SkillPacksRoot, agentfs.DiscoverOwnedSkills
	if shared {
		kind, root, discover = "shared_skills", agentfs.SharedRoot, agentfs.DiscoverSharedSkills
	}
	var catalog []agentfs.SkillManifest
	err := discover(ctx, s.Blobs, account, func(skill agentfs.SkillManifest) error {
		catalog = append(catalog, skill)
		return nil
	})
	if err != nil {
		return prompt.Fragment{}, err
	}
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
	if role == codingRole && j.planID != "" {
		approved, err := s.DB.ConversationPlan.Get(ctx, j.planID)
		if err != nil {
			return nil, err
		}
		fragments = append(fragments, requestContext("approved_plan", "agent runtime", "", approved.Markdown))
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

func promptRoute(language model.LanguageModel) string {
	if language == nil {
		return ""
	}
	return language.Provider() + "/" + language.Model()
}

func (p requestPrompt) project(messages []model.Message, refs modelMessageReferences) []model.Message {
	if p.privateImage {
		messages = redactImageReasoning(messages, prompt.ActiveTurn(messages))
	}
	return refs.project(withoutLegacyFinishCalls(messages))
}

func (p requestPrompt) prepare(ctx context.Context, language model.LanguageModel, history []model.Message, window prompt.Window, forceCompact bool) (core.PrepareStepResult, error) {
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
		return p.project(messages, refs)
	}
	request = project(request)
	compact := modelCompactor(language)
	compact.Force = forceCompact || next.NeedsCompaction()
	compact.OnCompaction = p.onCompaction
	compact.OnRetry = p.compactionRetry
	if p.pendingInputs > 0 {
		compact.PendingFrom = new(max(0, len(history)-p.pendingInputs))
	}
	if p.startCompaction != nil && language != nil {
		compact.Model = contextCompactionModel{LanguageModel: language, start: p.startCompaction}
	}
	compact.Transcript = func(history []model.Message) ([]model.Message, error) {
		messages, err := summaryWindow(next).Prefix(history)
		return prompt.DescribeMedia(project(messages)), err
	}
	compact.Assemble = func(prefix []model.Message) ([]model.Message, error) {
		if len(prefix) == len(history) {
			return slices.Clone(request), nil
		}
		messages, err := next.Prefix(prefix)
		return project(p.withBase(messages)), err
	}
	var compactedRequest []model.Message
	var compactedWindow prompt.Window
	compact.AssembleCompacted = func(candidate []model.Message, anchors []int) ([]model.Message, error) {
		if p.rewrite != nil {
			p.rewrite.Anchors = anchors
		}
		messages, window, err := p.prepareCompactedWindow(candidate, anchors, next)
		compactedRequest, compactedWindow = project(messages), window
		return compactedRequest, err
	}
	compacted, err := compact.Fit(relay.WithModelCall(ctx), language, "", history, p.tools)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	if compacted != nil {
		request, next = compactedRequest, compactedWindow
	}
	if p.projectMedia != nil {
		request, err = p.projectMedia(request)
		if err != nil {
			return core.PrepareStepResult{}, err
		}
	}
	projected := request
	if compact.Project != nil {
		projected = compact.Project(projected)
	}
	next.Observe(projected, core.ToolDefinitions(p.tools), promptRoute(language))
	state, err := next.Marshal()
	return core.PrepareStepResult{Messages: request, Tools: p.tools, History: compacted, ContextState: state}, err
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
