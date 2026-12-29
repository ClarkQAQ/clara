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

	"clara/ent/cloud/conversation"
	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/device"
	"clara/internal/relay"
	"clara/internal/runtimesettings"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/localtime"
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

func (r agentRole) canSelectWorkspace(plan bool) bool {
	return !r.subagent() || r == generalRole || r == verifierRole || plan
}

type requestPrompt struct {
	settings                 *runtimesettings.Store
	background               *prompt.BackgroundSummary
	summaryScope             prompt.SummaryScope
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
	has                      promptToolSet
	scope                    *tool.TaskScope
	startCompaction          func(context.Context) error
	onCompaction             func(bool)
	compactionRetry          func(context.Context, int, *core.ProviderError, time.Duration)
	pendingInputs            int
	memory                   []memoryChange
	timezone                 *time.Location
	messageReferences        func(context.Context, []model.Message) (modelMessageReferences, error)
}

func modelCompactor(language model.LanguageModel, settings *runtimesettings.Store) prompt.Compactor {
	limits := imageModelLimits(language)
	policy := settings.Limits().Compaction(limits.ModelLimits)
	window := limits.window
	if window <= 0 {
		window = prompt.DefaultContextWindow
	}
	compact := prompt.Compactor{BudgetTokens: window, MaxOutputTokens: limits.output, Policy: &policy,
		BudgetBytes: relay.MaxRequestBodyBytes / 2, MaxRetries: new(modelRetryLimit)}
	if projection, ok := language.(interface {
		Project([]model.Message) []model.Message
	}); ok {
		compact.Project = projection.Project
	}
	return compact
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
	zone, err := store.AccountTimezone(ctx, s.DB.AccountPreference, j.account)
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
	has := newPromptToolSet(tools)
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
				zone, _ = localtime.Load(f.Text)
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
	roots := []string{"local://" + agentfs.MountRoot}
	if j.conversation != "" {
		roots = append(roots, "local://"+agentfs.OutputRoot)
	}
	if j.personalizationAllowed() {
		roots = append(roots, "local://"+agentfs.InstructionsPath)
	}
	roots = append(roots,
		"local://"+agentfs.SharedRoot,
	)
	if !j.temporary {
		roots = append(roots, "local://"+agentfs.MemoryPath)
	}
	// Tool definitions and policy follow grants. Only the environment changes when hosts connect.
	remote := has.workspace() && role.canSelectWorkspace(j.inPlanMode()) && j.remoteWorkspaceAllowed()
	ssh := remote && s.Devices.SSHEnabled()
	localRoots := len(roots)
	if ssh {
		aliases, err := s.Devices.EnabledAliases(ctx, j.account)
		if err != nil {
			return requestPrompt{}, err
		}
		for _, alias := range aliases {
			roots = append(roots, "sftp://"+alias+"/")
		}
	}
	if remote {
		desktops, err := s.Devices.Desktops(ctx, j.account)
		if err != nil {
			return requestPrompt{}, err
		}
		device.ObserveDesktops(ctx, desktops)
		for _, d := range desktops {
			if !d.Enabled || !d.Online {
				continue
			}
			target := agentfs.Target{Scheme: "device", Alias: d.ID, Path: "/"}
			roots = append(roots, target.String())
			target.Path = d.Home
			description := fmt.Sprintf("Device %q (%s, %s) home %s", d.Name, d.Platform, d.Shell, target.String())
			fragments = append(fragments, liveFragment(requestContext("connected_device", "clara-cloud", d.ID, description)))
		}
		if len(roots) > localRoots {
			access += "_and_authorized_devices"
		}
	}
	var shell string
	if has["shell"] {
		shell = "Native shell of the selected remote host. Cloud local paths support file tools only."
	}
	if !ssh && agentfs.IsSSHWorkspace(cwd) {
		// Keep the real cwd for tool resolution until an explicit directory change.
		cwd = agentfs.ErrWorkspaceUnavailable.Error()
	}
	if has.workspace() {
		environment := prompt.Environment{Cwd: cwd, Shell: shell, WorkspaceRoots: roots, FileSystemAccess: access}
		fragments = append(fragments, environment.Fragments()...)
	}
	if s.Calendar != nil && has[calendarListToolName] {
		policy, err := prompts.Render("calendar-policy", !j.inPlanMode() && has[calendarCreateToolName])
		if err != nil {
			return requestPrompt{}, err
		}
		fragments = append(fragments, developerPolicy("calendar_instructions", policy))
	}
	result, err := assemblePrompt(j, role, mode, has, tools, fragments, remote, ssh)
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
	result.settings = s.Settings
	result.summaryScope = prompt.SummaryScope{Conversation: j.conversation, Branch: j.account, Source: string(role)}
	result.ssh = ssh
	result.scope = tasks
	result.resident = role == residentRole
	result.noMemory = !j.importantMemoryAllowed() || role.subagent() && !has["read"]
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
		name := profile.EffectiveDisplayName()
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

type promptToolSet map[string]bool

func newPromptToolSet(tools []tool.Tool) promptToolSet {
	has := make(promptToolSet, len(tools))
	for _, item := range tools {
		has[item.Info().Name] = true
	}
	return has
}

func (has promptToolSet) workspace() bool {
	return has["read"] || has[imageViewToolName] || has["write"] || has["edit"] || has["list"] || has["stat"] ||
		has["shell"] || has["pwd"] || has["clara__terminal__open"]
}

func assemblePrompt(j job, role agentRole, mode prompt.Mode, has promptToolSet, tools []tool.Tool, fragments []prompt.Fragment, remote, ssh bool) (requestPrompt, error) {
	data := struct {
		Role                          agentRole
		Tools                         promptToolSet
		Resident, Remote, SSH         bool
		ReadOnly, Write, Read, Search bool
		ProjectWorkspace, Project     bool
		WorkspacePath                 string
		Personalized, MemoryFiles     bool
	}{
		Role: role, Tools: has, Resident: role == residentRole, Remote: remote, SSH: ssh,
		ReadOnly: role.subagent() && role != generalRole && mode != prompt.Plan,
		Write:    has["write"] && mode != prompt.Plan, Read: has["read"], Search: has["search"],
		ProjectWorkspace: workspaceRoot(j.project) != "", Project: j.project != nil && j.project.ID != "",
		WorkspacePath: agentfs.ProjectPath(workspaceRoot(j.project)),
		Personalized:  j.personalizationAllowed(), MemoryFiles: !j.temporary,
	}
	paths, err := prompts.Render("workspace-paths", data)
	if err != nil {
		return requestPrompt{}, err
	}
	params := &prompt.Parameters{PlanInterface: "chat interface", OmitSSH: !ssh, Paths: paths, ExamplePath: (agentfs.Target{Scheme: "local", Path: data.WorkspacePath + "/main.go"}).String()}
	overrides := map[string]string{}
	if data.Resident {
		overrides["base"], err = prompts.Render("resident-base", data)
		if err != nil {
			return requestPrompt{}, err
		}
		mode = ""
		overrides["coding"] = ""
	}
	if !role.subagent() && has["clara__subagent__spawn"] {
		extra, err := prompts.Render("framework-child-tasks", data)
		if err != nil {
			return requestPrompt{}, err
		}
		overrides["subagents"] = prompt.Default("subagents") + "\n\n" + extra
	}
	config := prompt.Config{Identity: "Clara", RuntimeMode: j.runtimeMode, Mode: mode, Role: string(role), Subagent: role.subagent(), Approved: role == codingRole && j.planID != "",
		Tools: tools, Overrides: overrides, Parameters: params}
	roleTemplate := "coding-agent-role"
	switch role {
	case residentRole:
		roleTemplate = "resident-messaging"
	case pdfRole:
		roleTemplate = "pdf-agent-role"
	case generalRole:
		roleTemplate = "worker-agent-role"
	case verifierRole:
		roleTemplate = "verifier-agent-role"
	case researcherRole, "explorer", "reviewer":
		roleTemplate = "researcher-agent-role"
	}
	type policyTemplate struct {
		kind, name string
	}
	selected := []policyTemplate{{"agent_role", roleTemplate}}
	if role.subagent() && j.kind == "clara" {
		selected = append(selected, policyTemplate{"context_instructions", "child-delivery"})
	}
	if has.workspace() {
		selected = append(selected, policyTemplate{"permissions_instructions", "workspace-permissions"})
	}
	if !role.subagent() {
		selected = append(selected, policyTemplate{"context_instructions", "context-instructions"}, policyTemplate{"communication_style", "emoji-policy"})
		if has["message_search"] {
			selected = append(selected, policyTemplate{"message_history", "message-history"})
		}
	}
	if role == codingRole {
		selected = append(selected, policyTemplate{"interactive_replies", "interactive-replies"})
	}
	if has["pwd"] || has["read_output"] {
		selected = append(selected, policyTemplate{"tool_workflow", "tool-workflow"})
	}
	if has[faceExpressionToolName] {
		selected = append(selected, policyTemplate{"face_expression", "face-expression-policy"})
	}
	if j.importantMemoryAllowed() && has["read"] {
		selected = append(selected, policyTemplate{"account_memory", "account-memory"})
	}
	if data.Write && !role.subagent() {
		selected = append(selected, policyTemplate{"workspace_updates", "workspace-updates"})
		if j.importantMemoryAllowed() && data.MemoryFiles && data.Read && data.Search && has["edit"] {
			selected = append(selected, policyTemplate{"memory_updates", "memory-updates"})
		}
	}
	policies := make([]prompt.Fragment, 0, len(selected))
	for _, selection := range selected {
		text, err := prompts.Render(selection.name, data)
		if err != nil {
			return requestPrompt{}, err
		}
		if text != "" {
			policies = append(policies, developerPolicy(selection.kind, text))
		}
	}
	return requestPrompt{base: prompt.Base(config), fragments: append(append(policies, prompt.Policy(config)...), fragments...), tools: tools, has: has}, nil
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
	base := agentfs.ProjectPath(root)
	space := base
	target, err := agentfs.ResolveWorkspace(cwd, "", root)
	if err == nil && target.Scheme == "local" && strings.HasPrefix(target.Path, space+"/") {
		space = target.Path
	}
	files := agentfs.Files{Store: s.Blobs, Account: j.account, LocalRoot: root, Cwd: "local:///mnt", WorkspaceOptions: j.workspaceOptions()}
	rules, err := corefs.InstructionsFrom(ctx, files, corefs.Path(base), corefs.Path(space))
	if err != nil {
		return nil, err
	}
	if rules != "" {
		fragments = append(fragments, requestContext("workspace_instructions", "local://"+space, "local://"+base, rules))
	}
	return fragments, nil
}

func (s *Service) promptSkillCatalog(ctx context.Context, account string, shared bool) (prompt.Fragment, error) {
	kind, root := "skills", agentfs.MountRoot
	if shared {
		kind, root = "shared_skills", agentfs.SharedRoot
	}
	space := agentfs.Namespace{Store: s.Blobs, Account: account}
	catalog, err := space.SkillPreview(ctx, root)
	if err != nil || len(catalog.Hits) == 0 {
		return prompt.Fragment{}, err
	}
	text, err := prompts.Render("skill-catalog", struct {
		Root string
		blob.SearchPage
	}{root, catalog})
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
	if tasks != nil {
		items, err := tasks.List(ctx)
		if err != nil {
			return nil, err
		}
		items = slices.DeleteFunc(items, func(task tool.TaskInfo) bool { return task.Archived })
		if len(items) > 0 {
			for i := range items {
				items[i].Result, items[i].Error, items[i].Structured = "", "", nil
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
	return refs.project(messages)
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
	projectRequest := func(messages []model.Message) ([]model.Message, error) {
		messages = project(messages)
		if p.projectMedia != nil {
			return p.projectMedia(messages)
		}
		return messages, nil
	}
	request, err = projectRequest(request)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	compact := modelCompactor(language, p.settings)
	compact.Background, compact.Scope = p.background, p.summaryScope
	compact.Start = p.startCompaction
	compact.Definitions = p.scope.PromptDefinitions(p.tools)
	compact.Force = forceCompact
	compact.OnCompaction = p.onCompaction
	compact.OnRetry = p.compactionRetry
	if p.pendingInputs > 0 {
		compact.PendingFrom = new(max(0, len(history)-p.pendingInputs))
	}
	compact.Transcript = func(history []model.Message) ([]model.Message, error) {
		messages, err := summaryWindow(next).Prefix(history)
		return prompt.DescribeMedia(project(messages)), err
	}
	observe := func(window *prompt.Window, messages []model.Message) prompt.PrefixReport {
		if compact.Project != nil {
			messages = compact.Project(messages)
		}
		return window.Observe(messages, compact.Definitions, promptRoute(language))
	}
	compact.ActiveContextTokens = window.CalibratedTokens(observe(&next, request))
	compact.Assemble = func([]model.Message) ([]model.Message, error) {
		return request, nil
	}
	var compactedRequest []model.Message
	var compactedWindow prompt.Window
	compact.AssembleCompacted = func(candidate []model.Message, anchors []int) ([]model.Message, error) {
		if p.rewrite != nil {
			p.rewrite.Anchors = anchors
		}
		retainMCPSelections(history, candidate)
		messages, window, err := p.prepareCompactedWindow(candidate, anchors, next)
		if err != nil {
			return nil, err
		}
		compactedWindow = window
		compactedRequest, err = projectRequest(messages)
		return compactedRequest, err
	}
	compact.RestoreSummary(window)
	result, err := compact.FitStep(relay.WithModelCall(ctx), language, "", history, p.tools)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	if result.History != nil {
		request, next = compactedRequest, compactedWindow
		observe(&next, request)
	}
	result.Messages, result.Tools, result.RecordUsage = request, p.tools, compact.UsageRecorder(next)
	result.ContextState, err = compact.Checkpoint(next)
	return result, err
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
