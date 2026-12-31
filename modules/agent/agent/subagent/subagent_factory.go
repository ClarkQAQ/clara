package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	viewtools "clara/internal/selected/agent/agent/view"
	"clara/internal/selected/agent/cloud/toolpolicy"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/imagelimits"
	"clara/internal/selected/chat/cloud/redaction"
	"clara/internal/selected/chat/cloud/retry"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/storage/agent/transfer"
	"clara/internal/selected/storage/cloud/agentfs"
	terminaltools "clara/internal/selected/terminal/agent"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/subagent"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/id"
)

func (s *Service) Factory(j turnstate.Job, language model.LanguageModel, cwd func() string, terminals *terminal.Manager, imageViews *viewtools.Session, childMemory *atomic.Pointer[checkpoint.MemoryChange]) subagent.Factory {
	return func(ctx context.Context, spec subagent.Spec, scope *subagent.Scope) (subagent.Setup, error) {
		childRole := roles.Role(spec.Role)
		if !childRole.Subagent() || (childRole == roles.GeneralRole && j.Kind != "ordinary") || spec.ResumeSessionID != "" {
			return subagent.Setup{}, host.ErrInvalid
		}
		childLanguage, childEffort, err := s.ModelTools.SelectTaskModel(ctx, j, language, spec)
		if err != nil {
			return subagent.Setup{}, err
		}
		childLimits := imagelimits.ForModel(childLanguage)
		var taskTools []tool.Tool
		var childWorkspace agentfs.Files
		childCwd := cwd()
		if loc := spec.Location; loc != nil {
			if loc.Folder == "" {
				return subagent.Setup{}, errors.New("location requires a folder")
			}
			target, err := agentfs.ResolveWorkspace(loc.Folder, childCwd, turnstate.WorkspaceRoot(j.Project))
			if err != nil {
				return subagent.Setup{}, err
			}
			if loc.Machine != "" && loc.Machine != target.Alias && loc.Machine != target.Scheme {
				return subagent.Setup{}, errors.New("select a workspace folder on the requested machine")
			}
			childCwd = target.String()
		}
		if childRole.CanSelectWorkspace(j.InPlanMode()) {
			childWorkspace, taskTools = s.Workspace.WorkspaceTools(j, childCwd)
			if childRole != "explorer" && childRole != "reviewer" {
				taskTools = append(taskTools, terminaltools.ChildTerminals(terminals, childWorkspace)...)
			}
		} else {
			if spec.Location == nil {
				childCwd = agentfs.DefaultCwd
			}
			childWorkspace = agentfs.Files{Store: s.Blobs, Devices: s.Devices, Account: j.Account, LocalRoot: turnstate.WorkspaceRoot(j.Project),
				CwdSource: func() string { return childCwd }, WorkspaceOptions: s.Workspace.WorkspaceOptions(j)}
		}
		writable := childRole == roles.GeneralRole && !j.InPlanMode()
		files := childWorkspace.Tools()
		if writable {
			taskTools = append(taskTools, files.All()...)
		} else {
			taskTools = append(taskTools, files.Read())
		}
		taskTools = append(taskTools, s.Library.ChildTools(j, childWorkspace, writable)...)
		if writable && childWorkspace.RemoteAllowed {
			taskTools = append(taskTools, transfer.Tools(childWorkspace)...)
		}
		childImages := viewtools.New(childWorkspace, s.ImageReferenceSecrets, j.Conversation, id.New("image"), childLimits)
		if childRole != roles.VerifierRole {
			taskTools = append(taskTools, subagent.Tools(scope, false)...)
		}
		var privateTools []string
		taskTools = append(taskTools, s.ContextTools.List(j.Account, j.Conversation), s.ContextTools.Read(j.Account, j.Conversation))
		taskTools = append(taskTools, s.Extra.Read(j.Account)...)
		taskTools = append(taskTools, j.Web...)
		taskTools = j.MCP.AppendTools(taskTools, childRole)
		taskTools = j.AppendRecognitionTools(taskTools, childWorkspace)
		if j.ImageTimeout > 0 && writable {
			taskTools = append(taskTools, s.ImageTools.ImageTool(j, childWorkspace.CwdSource))
		}
		taskTools = childImages.AppendTool(taskTools)
		toolpolicy.Apply(taskTools)
		if childLimits.Supported {
			privateTools = []string{redaction.ImageViewToolName}
		}
		retryAttempt := 0
		waitingToRetry := false
		reportChildRetry := func(ctx context.Context, attempt int, cause *core.ProviderError, delay time.Duration) {
			var status retry.ModelRetryStatus
			if attempt > 0 {
				status = retry.RetryStatus(attempt, delay, cause)
			}
			status.Scope, status.ScopeID = "task", spec.Name
			s.Retry.EmitModelRetry(ctx, j, status)
		}
		childModel := retry.Model{LanguageModel: childLanguage, Start: func(ctx context.Context) (context.Context, error) {
			if waitingToRetry {
				reportChildRetry(ctx, 0, nil, 0)
				waitingToRetry = false
			}
			return ctx, ctx.Err()
		}}
		captureChild := func(ctx context.Context, _ model.Message) (json.RawMessage, error) {
			input, _, err := s.Prompting.CaptureInputContext(ctx, j, childWorkspace.CwdSource(), 0, false)
			if err != nil {
				return nil, err
			}
			if memory := childMemory.Load(); memory != nil {
				input.Fragments = append(input.Fragments, memory.Fragment())
			}
			return json.Marshal(input)
		}
		var childBackground prompt.BackgroundSummary
		prepareChild := func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			retryAttempt = 0
			if len(privateTools) > 0 {
				ctx = relay.WithPrivateResponseTool(ctx, privateTools...)
			}
			access, err := s.References.ActiveKnowledgeAccess(ctx, j)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			access.Writable = access.Writable && childRole == roles.GeneralRole && !j.InPlanMode()
			private := j.PrivateFilesUsed(childImages.PrivateUsed.Load())
			if private {
				imageViews.PrivateUsed.Store(true)
				ctx = relay.WithoutRequestBodyLogging(ctx)
			}
			history := redaction.RedactImageCalls(step.Messages)
			window, _ := prompt.LoadWindow(step.ContextState)
			frozen := window.Snapshot
			inputs := make([]prompt.InputSnapshot, len(step.Inputs))
			for i, saved := range step.Inputs {
				if err := json.Unmarshal(saved.Data, &inputs[i]); err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				inputs[i].At = saved.At
				frozen = inputs[i].Fragments
			}
			available := scope.PromptTools(taskTools)
			childPrompt, err := s.Prompting.Prompt(ctx, j, childRole, childWorkspace.CwdSource(), available, scope, frozen)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			if err := s.Prompting.AppendKnowledgePrompt(ctx, j, &childPrompt, access); err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			childPrompt.Background = prompt.SessionBackground(step, &childBackground)
			childPrompt.PendingInputs = prompt.PendingInputCount(step)
			childPrompt.PrivateImage = private
			childPrompt.OnCompaction = scope.ReportCompaction
			childPrompt.CompactionRetry = reportChildRetry
			childPrompt.Inputs = inputs
			childPrompt.ProjectMedia = func(messages []model.Message) ([]model.Message, error) {
				messages, viewed := childImages.Project(ctx, childPrompt, step.StepNumber, messages)
				if childImages.PrivateUsed.Load() {
					imageViews.PrivateUsed.Store(true)
				}
				if viewed != nil {
					ctx = relay.WithoutRequestBodyLogging(ctx)
				}
				return messages, ctx.Err()
			}
			result, err := childPrompt.Prepare(ctx, childLanguage, history, window, step.RecoverContext)
			ctx = device.WithToolWorkspace(ctx, childWorkspace.CwdSource())
			return agentfs.WithTimezone(relay.WithModelCall(ctx), childPrompt.Timezone), result, err
		}
		return subagent.Setup{Provider: childLanguage.Provider(), ModelName: childLanguage.Model(), RuntimeMode: j.RuntimeMode, Effort: childEffort, Model: childModel, Tools: taskTools, MaxRetries: new(retry.Limit),
			Location: &subagent.Location{Folder: childCwd},
			OnRetry: func(ctx context.Context, err *core.ProviderError, delay time.Duration) {
				retryAttempt++
				waitingToRetry = true
				reportChildRetry(ctx, retryAttempt, err, delay)
			},
			PrepareStep: prepareChild, CaptureInput: captureChild}, nil
	}
}
