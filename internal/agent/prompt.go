package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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

var (
	residentMemoryHeading = prompts.MustRender("resident-memory-heading", nil)
	truncatedSourceNotice = prompts.MustRender("truncated-source", nil)
)

type requestPrompt struct {
	system          string
	fragments       []prompt.Fragment
	tools           []tool.Tool
	compactionModel model.LanguageModel
}

type contextCompactionModel struct {
	model.LanguageModel
	start func(context.Context) error
}

func (m contextCompactionModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if err := m.start(ctx); err != nil {
		return nil, err
	}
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
	fragments, err := s.accountPromptContext(ctx, j, role, cwd)
	if err != nil {
		return requestPrompt{}, err
	}
	if role != researcherRole {
		if !restricted {
			skill, catalog, err := s.promptSkills(ctx, j.account)
			if err != nil {
				return requestPrompt{}, err
			}
			if skill != nil {
				tools = append(slices.Clone(tools), skill)
				fragments = append(fragments, catalog)
			}
		}
		fragments, err = s.appendRunContext(ctx, j, role, tasks, fragments)
		if err != nil {
			return requestPrompt{}, err
		}
	}
	mode, access := prompt.Execute, "account_workspace"
	if restricted {
		access = "project_workspace"
	}
	if role == codingRole && j.plan {
		mode = prompt.Plan
	}
	if mode == prompt.Plan || role == researcherRole {
		access = "read_only"
	}
	roots := []string{"local:///mnt/space"}
	if !restricted {
		roots = append(roots, "local:///mnt/AGENTS.md", "local:///mnt/skills", "local:///mnt/stickers")
	}
	if role == residentRole {
		aliases, err := s.Devices.EnabledAliases(ctx, j.account)
		if err != nil {
			return requestPrompt{}, err
		}
		for _, alias := range aliases {
			roots = append(roots, "sftp://"+alias+"/")
		}
		if len(aliases) > 0 && mode == prompt.Execute {
			access = "account_workspace_and_authorized_devices"
		}
	}
	command := promptToolDescription(tools, "exec_command")
	var shell string
	if command != "" {
		shell, err = prompts.Render("workspace-shell", role == residentRole && len(roots) > 4)
		if err != nil {
			return requestPrompt{}, err
		}
		if restricted {
			shell = "go-bash in the project workspace"
		}
	}
	at := time.Now()
	fragments = append(fragments, (prompt.Environment{Cwd: cwd, Shell: shell, CurrentDate: at.Format(time.DateOnly),
		Timezone: localtime.Zone(at), WorkspaceRoots: roots, FileSystemAccess: access}).Fragments()...)
	return assemblePrompt(role, mode, command, tools, fragments, restricted)
}

func promptToolDescription(tools []tool.Tool, name string) string {
	for _, item := range tools {
		if info := item.Info(); info.Name == name {
			return info.Description
		}
	}
	return ""
}

func assemblePrompt(role agentRole, mode prompt.Mode, command string, tools []tool.Tool, fragments []prompt.Fragment, restricted bool) (requestPrompt, error) {
	data := struct {
		Mode              prompt.Mode
		Resident, Plan    bool
		ReadOnly, CanCopy bool
		ProjectWorkspace  bool
		Command, Pwd      string
	}{
		Mode: mode, Resident: role == residentRole, Plan: mode == prompt.Plan,
		ReadOnly: mode == prompt.Plan || role == researcherRole, CanCopy: promptToolDescription(tools, "copy") != "",
		ProjectWorkspace: restricted,
		Command:          command, Pwd: promptToolDescription(tools, "pwd"),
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
	system, _ := prompt.Instructions(config)
	roleTemplate := "coding-agent-role"
	switch role {
	case residentRole:
		roleTemplate = "resident-messaging"
	case researcherRole:
		researcher, err := prompts.Render("researcher-system", nil)
		if err != nil {
			return requestPrompt{}, err
		}
		system += "\n\n" + researcher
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
	policies := make([]prompt.Fragment, 0, len(selected))
	for _, selection := range selected {
		text, err := prompts.Render(selection.name, data)
		if err != nil {
			return requestPrompt{}, err
		}
		policies = append(policies, developerPolicy(selection.kind, text))
	}
	return requestPrompt{system: system, fragments: append(append(policies, prompt.Policy(config)...), fragments...), tools: tools}, nil
}

func (s *Service) accountPromptContext(ctx context.Context, j job, role agentRole, cwd string) ([]prompt.Fragment, error) {
	var fragments []prompt.Fragment
	root := workspaceRoot(j.project)
	if root == "" {
		body, err := s.Blobs.Scope(blob.Instructions).Read(ctx, j.account, "/AGENTS.md")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if text := promptFile(body); text != "" {
			fragments = append(fragments, requestContext("workspace_instructions", "local://"+agentfs.InstructionsPath, "local:///mnt", text))
		}
	}
	space := agentfs.SpaceRoot
	target, err := agentfs.ResolveWorkspace(cwd, "", root)
	if err == nil && target.Scheme == "local" && strings.HasPrefix(target.Path, space+"/") {
		space = target.Path
	}
	files := agentfs.Files{Store: s.Blobs, Account: j.account, LocalRoot: root, Cwd: "local:///mnt/space"}
	rules, err := corefs.InstructionsFrom(ctx, files, corefs.Path(agentfs.SpaceRoot), corefs.Path(space))
	if err != nil {
		return nil, err
	}
	if rules != "" {
		fragments = append(fragments, requestContext("workspace_instructions", "local://"+space, "local://"+agentfs.SpaceRoot, rules))
	}
	if j.project.ID != "" {
		project, err := readProject(ctx, s.DB.Q, j.account, j.project.ID)
		if err != nil {
			return nil, err
		}
		if project.Instructions != "" {
			fragments = append(fragments, requestContext("project_instructions", project.ID, project.Title, project.Instructions))
		}
		if project.MemoryMode == "project" {
			fragments = append(fragments, requestContext("project_memory", project.ID, project.Title,
				"Use message_search with scope=all to retrieve relevant messages across chats in this project. Chats outside this project are unavailable."))
		}
	}
	if role == residentRole {
		const memory = "/.agents/MEMORY.md"
		body, err := s.Blobs.Read(ctx, j.account, memory)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if text := promptFile(body); text != "" {
			fragments = append(fragments, requestContext("memory", "local://"+agentfs.SpaceRoot+memory, "Clara", residentMemoryHeading+"\n\n"+text))
		}
		if j.title != "" {
			name, err := prompts.Render("resident-display-name", j.title)
			if err != nil {
				return nil, err
			}
			fragments = append(fragments, requestContext("display_name", "account preferences", "Clara", name))
		}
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

func (s *Service) promptSkills(ctx context.Context, account string) (tool.Tool, prompt.Fragment, error) {
	root := agentfs.SkillsRoot
	store := s.Blobs.Scope(blob.Skills)
	entries, err := store.List(ctx, account, "/")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, prompt.Fragment{}, nil
	}
	if err != nil {
		return nil, prompt.Fragment{}, err
	}
	paths := make(map[string]corefs.Path)
	type catalogItem struct{ Name, Path string }
	var catalog []catalogItem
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
			return nil, prompt.Fragment{}, err
		}
		paths[name] = corefs.Path(root + source)
		catalog = append(catalog, catalogItem{Name: name, Path: root + source})
	}
	if len(catalog) == 0 {
		return nil, prompt.Fragment{}, nil
	}
	catalogText, err := prompts.Render("skill-catalog", catalog)
	if err != nil {
		return nil, prompt.Fragment{}, err
	}
	files := agentfs.Files{Store: s.Blobs, Account: account, Cwd: "local:///mnt/space"}
	return tool.ReadSkill(files, paths), requestContext("skills", "local://"+root, "local:///mnt", catalogText+"\n"), nil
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
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if goal.State == "active" || goal.State == "paused" {
			fragments = append(fragments, requestContext("goal", "agent runtime", "", promptJSON(goal)))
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
	window, err := prompt.LoadWindow(raw)
	if err != nil || !samePromptCapabilities(window.Snapshot, p.fragments) {
		window = prompt.Window{}
	}
	request, next, err := window.Prepare(history, p.fragments)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	compact := modelCompactor(language)
	compact.Force = forceCompact
	compact.Model = p.compactionModel
	compact.Transcript = next.Prefix
	compact.Assemble = func(candidate []model.Message) ([]model.Message, error) {
		if len(candidate) == len(history) && (len(candidate) == 0 || &candidate[0] == &history[0]) {
			return request, nil
		}
		messages, _, err := (prompt.Window{}).Prepare(candidate, p.fragments)
		return messages, err
	}
	compacted, err := compact.Fit(ctx, language, p.system, history, p.tools)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	if compacted != nil {
		request, next, err = (prompt.Window{}).Prepare(compacted, p.fragments)
		if err != nil {
			return core.PrepareStepResult{}, err
		}
	}
	state, err := next.Marshal()
	return core.PrepareStepResult{System: &p.system, Messages: request, Tools: p.tools, History: compacted, ContextState: state}, err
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
