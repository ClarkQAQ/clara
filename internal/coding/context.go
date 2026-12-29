package coding

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"time"

	"clara/internal/setting"
	session "clara/internal/store/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/localtime"
)

func (c *Conversation) hostPolicies(role string, readOnly bool, has map[string]bool) []prompt.Fragment {
	var agent, permissions, rules, workflow string
	if role != "" {
		agent = "Current role: " + role + "."
	}
	if has["read"] || has["view"] || has["write"] || has["edit"] || has["shell"] || has["list"] || has["clara__terminal__open"] {
		permissions = "Native host paths resolve from cwd. ~/ expands to home."
		if runtime.GOOS == "windows" {
			permissions += " / is the root of the current drive or UNC share."
		}
	}
	if readOnly {
		permissions += " Shell and mutation tools are unavailable."
	} else if has["shell"] {
		permissions += " Shell runs as the current user. Use host SSH for remote access."
		if timeout := c.Host.Config.Tools.Shell.TimeoutSeconds; timeout != nil {
			permissions += fmt.Sprintf(" The shell timeout defaults to %d seconds when omitted.", *timeout)
		}
	}
	if has["fs_instructions"] {
		rules = "Clara supplies global instructions and project rules through cwd. Directory lookups return only project rules."
	}
	if has["glob"] || has["grep"] {
		workflow = "Searches include ignored files and skip .git unless explicitly targeted."
	}
	if has["clara__terminal__open"] {
		workflow += " Canceling a turn leaves terminals running."
	}
	var fragments []prompt.Fragment
	for _, section := range []struct{ name, text string }{
		{"permissions_instructions", permissions},
		{"agent_role", agent},
		{"context_instructions", rules},
		{"tool_workflow", workflow},
	} {
		text := strings.TrimSpace(section.text)
		if text == "" {
			continue
		}
		fragments = append(fragments, prompt.Fragment{Kind: section.name, Source: "host", Scope: "current agent", Lifecycle: "window", Role: model.MessageRoleDeveloper, Text: "<" + section.name + ">\n" + text + "\n</" + section.name + ">"})
	}
	return fragments
}

func (c *Conversation) environmentFragments(readOnly bool) []prompt.Fragment {
	return append(c.inputClock(), c.Workspace.environment(readOnly, nil)...)
}

func (c *Conversation) inputClock() []prompt.Fragment {
	at := c.Host.currentTime()
	return (prompt.Environment{CurrentDate: at.Format(time.DateOnly), Timezone: localtime.Zone(at)}).Fragments()
}

func (w Workspace) environment(readOnly bool, has map[string]bool) []prompt.Fragment {
	env := prompt.Environment{Cwd: w.Cwd, WorkspaceRoots: []string{w.Root}}
	if has == nil || has["shell"] || has["clara__terminal__open"] {
		env.Shell = tool.LocalShellName()
	}
	switch {
	case readOnly:
		env.FileSystemAccess = "read_only"
	case env.Shell != "" || has["write"] || has["edit"] || has["remove"] || has["move"] || has["copy"] || has["mkdir"]:
		env.FileSystemAccess = "unrestricted"
	case has["read"] || has["view"] || has["list"]:
		env.FileSystemAccess = "read_only"
	}
	return env.Fragments()
}

// Drop obsolete request-only fields without altering transcript anchors or data.
func migrateEnvironmentWindow(window prompt.Window) prompt.Window {
	obsolete := func(f prompt.Fragment) bool {
		if f.Kind != "environment" {
			return false
		}
		switch f.Source {
		case "project_root", "model", "image_input", "effective_context_window", "local_datetime", "timestamp":
			return true
		}
		return false
	}
	return window.Without(obsolete)
}

func (c *Conversation) compactor(profile setting.Model) prompt.Compactor {
	config := c.CurrentConfig()
	policy := config.CompactionPolicy(profile)
	connection := config.Connection()
	compactor := prompt.Compactor{BudgetTokens: profile.WindowTokens(), MaxOutputTokens: profile.MaxOutputTokens,
		Policy: &policy, MaxRetries: new(retryLimit(connection))}
	if !profile.Images() {
		compactor.Project = withoutImages
	}
	if c.Host.Models == nil {
		images := compactor.Project
		completions := connection.WireAPI == "completions"
		replay := profile.ReplayReasoning || model.RequiresReasoningReplay(profile.ID)
		compactor.Project = func(messages []model.Message) []model.Message {
			if images != nil {
				messages = images(messages)
			}
			return projectedReasoning(messages, completions, replay)
		}
	}
	return compactor
}

func projectedReasoning(messages []model.Message, completions, replay bool) []model.Message {
	messages = model.ProjectScriptResumes(messages)
	if completions {
		return model.ProjectReasoning(messages, true)
	}
	return model.ProjectResponses(messages, replay)
}

func requestSignature(model model.LanguageModel, wireAPI string, images bool, base string, definitions []model.ToolInfo) (string, error) {
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode([]any{model.Provider(), model.Model(), wireAPI, images, base, definitions}); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Older checkpoints store usage separately from the model projection.
func activeContextTokens(step core.PrepareStepFunctionOptions, meta session.Meta, window prompt.Window, report prompt.PrefixReport, request []model.Message, definitions []model.ToolInfo) (int64, error) {
	if window.Projection != nil && window.Projection.ReportedTokens == 0 {
		if len(step.Steps) > 0 {
			window.RecordUsage(step.Steps[len(step.Steps)-1].Usage)
		} else if meta.LastUsage != nil && meta.ContextMessageCount > window.MessageCount && meta.ContextMessageCount <= len(step.Messages) {
			window.RecordUsage(*meta.LastUsage)
		}
	}
	if calibrated := window.CalibratedTokens(report); calibrated != nil {
		return *calibrated, nil
	}
	estimate, err := prompt.Measure("", request, definitions)
	return estimate.Tokens, err
}

func (c *Conversation) fold(ctx context.Context) error {
	return c.Session.RewritePrompt(ctx, func(history []model.Message, raw json.RawMessage, pinned []core.InputSnapshot) ([]model.Message, json.RawMessage, error) {
		folded, err := prompt.FoldHistory(history, "Earlier exchanges were folded. Use message_search to retrieve their text when needed.")
		if err != nil {
			return nil, nil, err
		}
		window, err := prompt.LoadWindow(raw)
		if err != nil {
			return nil, nil, err
		}
		inputs, err := decodeInputSnapshots(pinned)
		if err != nil {
			return nil, nil, err
		}
		if len(inputs) > 0 {
			_, window, err = window.PrepareInputs(history, inputs[len(inputs)-1].Fragments, "", inputs)
			if err != nil {
				return nil, nil, err
			}
		}
		if !window.Matches(history) {
			return folded, nil, nil
		}
		next, err := window.Remap(folded, prompt.FoldedAnchors(history))
		if err != nil {
			return nil, nil, err
		}
		checkpoint, err := next.Marshal()
		return folded, checkpoint, err
	})
}
