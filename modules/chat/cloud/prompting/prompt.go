package prompting

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"clara/ent/cloud/conversation"
	msgcontract "clara/internal/selected/channels/agent/contract"
	plantools "clara/internal/selected/chat/agent/plan"
	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/imagelimits"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/internal/selected/chat/cloud/redaction"
	"clara/internal/selected/chat/cloud/retry"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/subagent"
	"clara/pkg/util/localtime"
)

type Request struct {
	settings                 *runtimesettings.Store
	Background               *prompt.BackgroundSummary
	summaryScope             prompt.SummaryScope
	Rewrite                  *checkpoint.Rewrite
	ProjectMedia             func([]model.Message) ([]model.Message, error)
	Base                     string
	Fragments                []prompt.Fragment
	Inputs                   []prompt.InputSnapshot
	resident                 bool
	ssh                      bool
	noMemory                 bool
	PrivateImage             bool
	Conversation, ApprovedID string
	Tools                    []tool.Tool
	Has                      promptToolSet
	Scope                    *subagent.Scope
	StartCompaction          func(context.Context) error
	OnCompaction             func(bool)
	CompactionRetry          func(context.Context, int, *core.ProviderError, time.Duration)
	PendingInputs            int
	Memory                   []checkpoint.MemoryChange
	Timezone                 *time.Location
	messageReferences        func(context.Context, []model.Message) (chatlog.ModelMessageReferences, error)
}

func AgentBase(language model.LanguageModel, base string) string {
	allRequests, agent := host.ModelPrompts(language)
	return prompt.WithModelInstructions(base, allRequests, agent)
}

func ModelCompactor(language model.LanguageModel, settings *runtimesettings.Store) prompt.Compactor {
	limits := imagelimits.ForModel(language)
	policy := settings.Limits().Compaction(limits.ModelLimits)
	window := limits.Window
	if window <= 0 {
		window = prompt.DefaultContextWindow
	}
	allRequests, _ := host.ModelPrompts(language)
	compact := prompt.Compactor{BudgetTokens: window, MaxOutputTokens: limits.Output, Policy: &policy,
		BudgetBytes: settings.Limits().ModelRequestBytes / 2, MaxRetries: new(retry.Limit),
		SummarySystem: new(prompt.WithModelInstructions("", allRequests, ""))}
	if projection, ok := language.(interface {
		Project([]model.Message) []model.Message
	}); ok {
		compact.Project = projection.Project
	}
	return compact
}

func DeveloperPolicy(kind, text string) prompt.Fragment {
	return prompt.Fragment{Kind: kind, Source: "clara-cloud", Lifecycle: "window", Role: model.MessageRoleDeveloper,
		Text: "<" + kind + ">\n" + text + "\n</" + kind + ">"}
}

func RequestContext(kind, source, scope, text string) prompt.Fragment {
	return prompt.Fragment{Kind: kind, Source: source, Scope: scope, Lifecycle: "step", Role: model.MessageRoleUser, Text: text}
}

func LiveFragment(fragment prompt.Fragment) prompt.Fragment {
	fragment.Lifecycle = "live"
	return fragment
}

func inputFragment(f prompt.Fragment) bool {
	return f.Kind == "workspace_instructions" || f.Kind == "skills" && f.Role == model.MessageRoleUser ||
		f.Kind == "environment" && (f.Source == "current_date" || f.Source == "timezone")
}

func (s *Service) CaptureInputContext(ctx context.Context, j turnstate.Job, cwd string, at int, withSkills bool) (prompt.InputSnapshot, *time.Location, error) {
	var input prompt.InputSnapshot
	zone, err := store.AccountTimezone(ctx, s.DB.AccountPreference, j.Account)
	if err != nil {
		return input, nil, err
	}
	input.At, input.Role = at, model.MessageRoleUser
	input.Kinds = []string{"workspace_instructions", "skills"}
	input.Fragments, err = s.AccountPromptContext(ctx, j, agentfs.WorkspaceCwd(cwd, turnstate.WorkspaceRoot(j.Project)))
	if err != nil {
		return input, nil, err
	}
	if withSkills && j.PersonalizationAllowed() {
		owned, err := s.PromptSkillCatalog(ctx, j.Account, false)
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

func (s *Service) Prompt(ctx context.Context, j turnstate.Job, role roles.Role, cwd string, tools []tool.Tool, tasks *subagent.Scope, previous ...[]prompt.Fragment) (Request, error) {
	root := turnstate.WorkspaceRoot(j.Project)
	cwd = agentfs.WorkspaceCwd(cwd, root)
	restricted := root != ""
	has := NewPromptToolSet(tools)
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
		input, currentZone, err := s.CaptureInputContext(ctx, j, cwd, 0, !role.Subagent())
		if err != nil {
			return Request{}, err
		}
		fragments, zone = input.Fragments, currentZone
	}
	if !role.Subagent() && j.PersonalizationAllowed() {
		shared, err := s.PromptSkillCatalog(ctx, j.Account, true)
		if err != nil {
			return Request{}, err
		}
		if shared.Text != "" {
			fragments = append(fragments, LiveFragment(shared))
		}
	}
	if !role.Subagent() {
		fragments, err = s.appendRunContext(ctx, j, role, tasks, fragments)
		if err != nil {
			return Request{}, err
		}
	}
	mode, access := prompt.Execute, "account_workspace"
	if restricted {
		access = "project_workspace"
	}
	if j.InPlanMode() {
		mode = prompt.Plan
	}
	if role.Subagent() && role != roles.GeneralRole && !has["shell"] && mode != prompt.Plan {
		access = "read_only"
	}
	roots := []string{"local://" + agentfs.MountRoot}
	if j.Conversation != "" {
		roots = append(roots, "local://"+agentfs.OutputRoot)
	}
	if j.PersonalizationAllowed() {
		roots = append(roots, "local://"+agentfs.InstructionsPath)
	}
	roots = append(roots,
		"local://"+agentfs.SharedRoot,
	)
	if !j.Temporary {
		roots = append(roots, "local://"+agentfs.MemoryPath)
	}
	// Tool definitions and policy follow grants. Only the environment changes when hosts connect.
	remote := has.workspace() && role.CanSelectWorkspace(j.InPlanMode()) && j.RemoteWorkspaceAllowed()
	ssh := remote && s.Devices.SSHEnabled()
	localRoots := len(roots)
	if ssh {
		aliases, err := s.Devices.EnabledAliases(ctx, j.Account)
		if err != nil {
			return Request{}, err
		}
		for _, alias := range aliases {
			roots = append(roots, "sftp://"+alias+"/")
		}
	}
	if remote {
		desktops, err := s.Devices.Desktops(ctx, j.Account)
		if err != nil {
			return Request{}, err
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
			fragments = append(fragments, LiveFragment(RequestContext("connected_device", "clara-cloud", d.ID, description)))
		}
		if s.Devices != nil && s.Devices.Containers != nil {
			containers, err := s.Devices.Containers.References(ctx, j.Account)
			if err != nil {
				return Request{}, err
			}
			for _, c := range containers {
				root := (agentfs.Target{Scheme: "container", Alias: c.ID, Path: "/"}).String()
				roots = append(roots, root)
				fragments = append(fragments, LiveFragment(RequestContext("container", "clara-cloud", c.ID, fmt.Sprintf("Container %q at %s", c.Name, root))))
			}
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
	for _, group := range s.Extra {
		if group.Policy == nil {
			continue
		}
		name, policy, err := group.Policy(has, j.InPlanMode())
		if err != nil {
			return Request{}, err
		}
		if name != "" {
			fragments = append(fragments, DeveloperPolicy(name, policy))
		}
	}
	result, err := AssemblePrompt(j, role, mode, has, tools, fragments, remote, ssh)
	if err != nil {
		return Request{}, err
	}
	identity, err := s.promptIdentity(ctx, j, role)
	if err != nil {
		return Request{}, err
	}
	if identity != "" {
		result.Fragments = append(result.Fragments, LiveFragment(DeveloperPolicy("agent_identity", identity)))
	}
	result.settings = s.Settings
	result.summaryScope = prompt.SummaryScope{Conversation: j.Conversation, Branch: j.Account, Source: string(role)}
	result.ssh = ssh
	result.Scope = tasks
	result.resident = role == roles.ResidentRole
	result.noMemory = !j.ImportantMemoryAllowed() || role.Subagent() && !has["read"]
	result.Conversation, result.ApprovedID = j.Conversation, j.PlanID
	result.Timezone = zone
	result.messageReferences = func(ctx context.Context, history []model.Message) (chatlog.ModelMessageReferences, error) {
		return s.History.ModelMessageReferences(ctx, j, history)
	}
	return result, nil
}

func (s *Service) promptIdentity(ctx context.Context, j turnstate.Job, role roles.Role) (string, error) {
	if role.Subagent() {
		return "", nil
	}
	var data struct{ AgentName, Account string }
	if role == roles.ResidentRole {
		name, err := s.DB.Conversation.Query().Where(conversation.IDEQ(j.Conversation),
			conversation.AccountIDEQ(j.Account), conversation.KindEQ(conversation.KindClara)).Select(conversation.FieldTitle).String(ctx)
		if err != nil {
			return "", err
		}
		data.AgentName = host.PromptJSON(name)
	}
	if j.PersonalizationAllowed() {
		profile, err := s.DB.AccountProfile(ctx, j.Account)
		if err != nil {
			return "", err
		}
		name := profile.EffectiveDisplayName()
		if name != "" || profile.Email != "" {
			data.Account = host.PromptJSON(struct {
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

func PromptToolDescription(tools []tool.Tool, name string) string {
	for _, item := range tools {
		if info := item.Info(); info.Name == name {
			return info.Description
		}
	}
	return ""
}

type promptToolSet map[string]bool

func NewPromptToolSet(tools []tool.Tool) promptToolSet {
	has := make(promptToolSet, len(tools))
	for _, item := range tools {
		has[item.Info().Name] = true
	}
	return has
}

func (has promptToolSet) workspace() bool {
	return has["read"] || has[redaction.ImageViewToolName] || has["write"] || has["edit"] || has["clara__library__list"] || has["clara__library__search"] || has["clara__library__stat"] ||
		has["shell"] || has["clara__source__list"] || has["clara__terminal__open"]
}

func AssemblePrompt(j turnstate.Job, role roles.Role, mode prompt.Mode, has promptToolSet, tools []tool.Tool, fragments []prompt.Fragment, remote, ssh bool) (Request, error) {
	data := struct {
		Role                          roles.Role
		Tools                         promptToolSet
		Resident, Remote, SSH         bool
		ReadOnly, Write, Read, Search bool
		ProjectWorkspace, Project     bool
		WorkspacePath                 string
		Personalized, MemoryFiles     bool
	}{
		Role: role, Tools: has, Resident: role == roles.ResidentRole, Remote: remote, SSH: ssh,
		ReadOnly: role.Subagent() && role != roles.GeneralRole && !has["shell"] && mode != prompt.Plan,
		Write:    has["write"] && mode != prompt.Plan, Read: has["read"], Search: has["clara__library__list"],
		ProjectWorkspace: turnstate.WorkspaceRoot(j.Project) != "", Project: j.Project != nil && j.Project.ID != "",
		WorkspacePath: agentfs.ProjectPath(turnstate.WorkspaceRoot(j.Project)),
		Personalized:  j.PersonalizationAllowed(), MemoryFiles: !j.Temporary,
	}
	paths, err := prompts.Render("workspace-paths", data)
	if err != nil {
		return Request{}, err
	}
	params := &prompt.Parameters{PlanInterface: "chat interface", OmitSSH: !ssh, Paths: paths, ExamplePath: (agentfs.Target{Scheme: "local", Path: data.WorkspacePath + "/main.go"}).String()}
	overrides := map[string]string{}
	if data.Resident {
		overrides["base"], err = prompts.Render("resident-base", data)
		if err != nil {
			return Request{}, err
		}
		mode = ""
		overrides["coding"] = ""
	}
	if !role.Subagent() && has["clara__subagent__spawn"] {
		extra, err := prompts.Render("framework-child-tasks", data)
		if err != nil {
			return Request{}, err
		}
		overrides["subagents"] = prompt.Default("subagents") + "\n\n" + extra
	}
	config := prompt.Config{Identity: "Clara", RuntimeMode: j.RuntimeMode, Mode: mode, Role: string(role), Subagent: role.Subagent(), Approved: role == roles.CodingRole && j.PlanID != "",
		Tools: tools, Overrides: overrides, Parameters: params}
	roleTemplate := "coding-agent-role"
	switch role {
	case roles.ResidentRole:
		roleTemplate = "resident-messaging"

	case roles.GeneralRole:
		roleTemplate = "worker-agent-role"
	case roles.VerifierRole:
		roleTemplate = "verifier-agent-role"
	case roles.ResearcherRole, "explorer", "reviewer":
		roleTemplate = "researcher-agent-role"
	}
	type policyTemplate struct {
		kind, name string
	}
	selected := []policyTemplate{{"agent_role", roleTemplate}}
	if role.Subagent() && j.Kind == "clara" {
		selected = append(selected, policyTemplate{"context_instructions", "child-delivery"})
	}
	if has.workspace() {
		selected = append(selected, policyTemplate{"permissions_instructions", "workspace-permissions"})
	}
	if !role.Subagent() {
		selected = append(selected, policyTemplate{"context_instructions", "context-instructions"}, policyTemplate{"communication_style", "emoji-policy"})
		if has["clara__context__list"] {
			selected = append(selected, policyTemplate{"message_history", "message-history"})
		}
	}
	if role == roles.CodingRole {
		selected = append(selected, policyTemplate{"interactive_replies", "interactive-replies"})
	}
	if has["read"] || has["clara__source__list"] {
		selected = append(selected, policyTemplate{"tool_workflow", "tool-workflow"})
	}
	if has[msgcontract.FaceExpressionToolName] {
		selected = append(selected, policyTemplate{"clara__face__set_expression", "face-expression-policy"})
	}
	if j.ImportantMemoryAllowed() && has["read"] {
		selected = append(selected, policyTemplate{"account_memory", "account-memory"})
	}
	if data.Write && !role.Subagent() {
		selected = append(selected, policyTemplate{"workspace_updates", "workspace-updates"})
		if j.ImportantMemoryAllowed() && data.MemoryFiles && data.Read && data.Search && has["edit"] {
			selected = append(selected, policyTemplate{"memory_updates", "memory-updates"})
		}
	}
	policies := make([]prompt.Fragment, 0, len(selected))
	for _, selection := range selected {
		text, err := prompts.Render(selection.name, data)
		if err != nil {
			return Request{}, err
		}
		if text != "" {
			policies = append(policies, DeveloperPolicy(selection.kind, text))
		}
	}
	return Request{Base: prompt.Base(config), Fragments: append(append(policies, prompt.Policy(config)...), fragments...), Tools: tools, Has: has}, nil
}

// Refresh only the unedited former account template when building a request.
// Both the stored file and any user customization stay intact.
var formerPersonalTemplate = strings.ReplaceAll(blob.DefaultInstructions(blob.ResidentInstructions), "clara__message__send", "message_send")

func (s *Service) AccountPromptContext(ctx context.Context, j turnstate.Job, cwd string) ([]prompt.Fragment, error) {
	var fragments []prompt.Fragment
	root := turnstate.WorkspaceRoot(j.Project)
	body, err := s.Workspace.WorkspaceNamespace(j).Read(ctx, agentfs.InstructionsPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if len(body) != 0 {
		instructions := string(body)
		if j.Kind == "clara" && instructions == formerPersonalTemplate {
			instructions = blob.DefaultInstructions(blob.ResidentInstructions)
		}
		fragments = append(fragments, RequestContext("workspace_instructions", "local://"+agentfs.InstructionsPath, "local:///mnt", instructions))
	}
	base := agentfs.ProjectPath(root)
	space := base
	target, err := agentfs.ResolveWorkspace(cwd, "", root)
	if err == nil && target.Scheme == "local" && strings.HasPrefix(target.Path, space+"/") {
		space = target.Path
	}
	files := agentfs.Files{Store: s.Blobs, Account: j.Account, LocalRoot: root, Cwd: "local:///mnt", WorkspaceOptions: j.WorkspaceOptions()}
	rules, err := corefs.InstructionsFrom(ctx, files, corefs.Path(base), corefs.Path(space))
	if err != nil {
		return nil, err
	}
	if rules != "" {
		fragments = append(fragments, RequestContext("workspace_instructions", "local://"+space, "local://"+base, rules))
	}
	return fragments, nil
}

func (s *Service) PromptSkillCatalog(ctx context.Context, account string, shared bool) (prompt.Fragment, error) {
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
	return RequestContext(kind, "local://"+root, "local:///mnt", text+"\n"), nil
}

func (s *Service) appendRunContext(ctx context.Context, j turnstate.Job, role roles.Role, tasks *subagent.Scope, fragments []prompt.Fragment) ([]prompt.Fragment, error) {
	plan, err := (plantools.Store{Events: s.Events, Job: j}).GetPlan(ctx)
	if err != nil {
		return nil, err
	}
	if len(plan.Steps) > 0 {
		fragments = append(fragments, RequestContext("plan", "agent runtime", "", host.PromptJSON(plan)))
	}
	if role == roles.CodingRole && j.PlanID != "" {
		approved, err := s.DB.ConversationPlan.Get(ctx, j.PlanID)
		if err != nil {
			return nil, err
		}
		fragments = append(fragments, RequestContext("approved_plan", "agent runtime", "", approved.Markdown))
	}
	if tasks != nil {
		items, err := tasks.List(ctx)
		if err != nil {
			return nil, err
		}
		items = slices.DeleteFunc(items, func(task subagent.Info) bool { return task.Archived })
		if len(items) > 0 {
			for i := range items {
				items[i].Result, items[i].Error, items[i].Structured = "", "", nil
			}
			fragments = append(fragments, RequestContext("tasks", "agent runtime", "", host.PromptJSON(items)))
		}
	}
	return fragments, nil
}

func PromptRoute(language model.LanguageModel) string {
	if language == nil {
		return ""
	}
	return language.Provider() + "/" + language.Model()
}

func (p Request) Project(messages []model.Message, refs chatlog.ModelMessageReferences) []model.Message {
	if p.PrivateImage {
		messages = redaction.RedactImageReasoning(messages, prompt.ActiveTurn(messages))
	}
	return refs.Project(projectRuntimeReminders(messages))
}

// Refresh generated guidance in model requests without editing saved messages.
func projectRuntimeReminders(messages []model.Message) []model.Message {
	var projected []model.Message
	for i, item := range messages {
		if item.Role != model.MessageRoleUser || item.Metadata == nil || len(item.Content) != 1 {
			continue
		}
		part, ok := model.AsMessagePart[model.TextPart](item.Content[0])
		if !ok {
			continue
		}
		text := part.Text
		switch item.Metadata.Kind {
		case "reply_reminder":
			if strings.HasPrefix(text, "Runtime delivery reminder:") {
				text = strings.Replace(text, "tools.message_send({channel, text})", "tools.clara__message__send({channel, text})", 1)
			}
		case "review_reminder":
			if strings.HasPrefix(text, "These reports have unchecked acceptance criteria.") {
				if _, ids, found := strings.Cut(text, "Report IDs: "); found {
					text = msgcontract.ReviewReminderText + ids
				}
			}
		}
		if text == part.Text {
			continue
		}
		if projected == nil {
			projected = slices.Clone(messages)
		}
		part.Text = text
		projected[i].Content = []model.MessagePart{part}
	}
	if projected != nil {
		return projected
	}
	return messages
}

func (p Request) Prepare(ctx context.Context, language model.LanguageModel, history []model.Message, window prompt.Window, forceCompact bool) (core.PrepareStepResult, error) {
	p.Base = AgentBase(language, p.Base)
	request, next, err := p.PrepareWindow(history, window)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	var refs chatlog.ModelMessageReferences
	if p.messageReferences != nil {
		refs, err = p.messageReferences(ctx, history)
		if err != nil {
			return core.PrepareStepResult{}, err
		}
	}
	project := func(messages []model.Message) []model.Message {
		return p.Project(messages, refs)
	}
	projectRequest := func(messages []model.Message) ([]model.Message, error) {
		messages = project(messages)
		if p.ProjectMedia != nil {
			return p.ProjectMedia(messages)
		}
		return messages, nil
	}
	request, err = projectRequest(request)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	compact := ModelCompactor(language, p.settings)
	compact.Background, compact.Scope = p.Background, p.summaryScope
	compact.Start = p.StartCompaction
	compact.Definitions = p.Scope.PromptDefinitions(p.Tools)
	compact.Force = forceCompact
	compact.OnCompaction = p.OnCompaction
	compact.OnRetry = p.CompactionRetry
	if p.PendingInputs > 0 {
		compact.PendingFrom = new(max(0, len(history)-p.PendingInputs))
	}
	compact.Transcript = func(history []model.Message) ([]model.Message, error) {
		messages, err := SummaryWindow(next).Prefix(history)
		return prompt.DescribeMedia(project(messages)), err
	}
	observe := func(window *prompt.Window, messages []model.Message) prompt.PrefixReport {
		if compact.Project != nil {
			messages = compact.Project(messages)
		}
		return window.Observe(messages, compact.Definitions, PromptRoute(language))
	}
	compact.ActiveContextTokens = window.CalibratedTokens(observe(&next, request))
	compact.Assemble = func([]model.Message) ([]model.Message, error) {
		return request, nil
	}
	var compactedRequest []model.Message
	var compactedWindow prompt.Window
	compact.AssembleCompacted = func(candidate []model.Message, anchors []int) ([]model.Message, error) {
		if p.Rewrite != nil {
			p.Rewrite.Anchors = anchors
		}
		messages, window, err := p.PrepareCompactedWindow(candidate, anchors, next)
		if err != nil {
			return nil, err
		}
		compactedWindow = window
		compactedRequest, err = projectRequest(messages)
		return compactedRequest, err
	}
	compact.RestoreSummary(window)
	result, err := compact.FitStep(relay.WithModelCall(ctx), language, "", history, p.Tools)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	if result.History != nil {
		request, next = compactedRequest, compactedWindow
		observe(&next, request)
	}
	result.Messages, result.Tools, result.RecordUsage = request, p.Tools, compact.UsageRecorder(next)
	result.ContextState, err = compact.Checkpoint(next)
	return result, err
}
