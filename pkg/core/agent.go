// Package core provides the Agent runtime, sessions, and ACP protocol adapters.
package core

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"clara/pkg/codemode"
	modelapi "clara/pkg/model"
	"clara/pkg/util/id"
	"clara/pkg/util/transferidle"
)

// StepResult represents the result of a single step in an agent execution.
type StepResult struct {
	Response
	Messages []Message
}

// stepExecutionResult encapsulates the result of executing a step with stream processing.
type stepExecutionResult struct {
	StepResult     StepResult
	ShouldContinue bool
}

// StopCondition defines a function that determines when an agent should stop executing.
type StopCondition = func(steps []StepResult) bool

// StepCountIs returns a stop condition that stops after the specified number of steps.
func StepCountIs(stepCount int) StopCondition {
	return func(steps []StepResult) bool {
		return len(steps) >= stepCount
	}
}

// HasToolCall returns a stop condition that stops when the specified tool is called in the last step.
func HasToolCall(toolName string) StopCondition {
	return func(steps []StepResult) bool {
		if len(steps) == 0 {
			return false
		}
		lastStep := steps[len(steps)-1]
		toolCalls := lastStep.Content.ToolCalls()
		for _, toolCall := range toolCalls {
			if toolCall.ToolName == toolName {
				return true
			}
		}
		for _, result := range lastStep.Content.ToolResults() {
			if result.ToolName == "codemode" && slices.ContainsFunc(ScriptDetails(result.ClientMetadata).Calls, func(c ScriptReceipt) bool {
				return c.Name == toolName
			}) {
				return true
			}
		}
		return false
	}
}

// HasContent returns a stop condition that stops when the specified content type appears in the last step.
func HasContent(contentType ContentType) StopCondition {
	return func(steps []StepResult) bool {
		if len(steps) == 0 {
			return false
		}
		lastStep := steps[len(steps)-1]
		for _, content := range lastStep.Content {
			if content.GetType() == contentType {
				return true
			}
		}
		return false
	}
}

// FinishReasonIs returns a stop condition that stops when the specified finish reason occurs.
func FinishReasonIs(reason FinishReason) StopCondition {
	return func(steps []StepResult) bool {
		if len(steps) == 0 {
			return false
		}
		lastStep := steps[len(steps)-1]
		return lastStep.FinishReason == reason
	}
}

// MaxTokensUsed returns a stop condition that stops when total token usage exceeds the specified limit.
func MaxTokensUsed(maxTokens int64) StopCondition {
	return func(steps []StepResult) bool {
		var totalTokens int64
		for _, step := range steps {
			totalTokens += step.Usage.TotalTokens
		}
		return totalTokens >= maxTokens
	}
}

// PrepareStepFunctionOptions contains the options for preparing a step in an agent execution.
type PrepareStepFunctionOptions struct {
	session *Session
	// Tools is the local catalog after the call's ActiveTools selection.
	Tools          []AgentTool
	DisableHandoff bool
	// RecoverContext requests forced compaction before the only retry of
	// this step. Messages excludes the failed model attempt.
	RecoverContext bool
	Steps          []StepResult
	StepNumber     int
	Model          LanguageModel
	Messages       []Message
	ContextState   json.RawMessage
	Inputs         []InputSnapshot
	// PendingInputs keeps the input boundary across a retry after Inputs were committed.
	PendingInputs int
	// MaxRetries is the request retry policy supplied by the call or agent.
	MaxRetries *int
}

// PrepareStepResult contains the result of preparing a step in an agent execution.
type PrepareStepResult struct {
	Model    LanguageModel
	Messages []Message
	// Compacted marks a blocking summary for this generation. A background
	// handoff does not consume the single blocking recovery opportunity.
	Compacted bool
	// A positive ContextWindow enables overflow recovery. On recovery the
	// host must return a compacted History before another request is sent.
	ContextWindow int64
	// MaxOutputTokens is the intended output limit before context clamping.
	// It detects early length stops and does not change the provider request.
	MaxOutputTokens int64
	// History replaces the working transcript and, when configured, checkpoints it.
	// Messages can separately add context for the current request.
	History         []Message
	System          *string
	ToolChoice      *ToolChoice
	ActiveTools     []string
	DisableAllTools bool
	DisableHandoff  bool
	// Nil inherits the call effort. An empty value restores the model default.
	ReasoningEffort *modelapi.ReasoningEffort
	Tools           []AgentTool
	// ContextState checkpoints host state; nil keeps it, JSON null clears it.
	ContextState json.RawMessage
	// RecordUsage updates the prepared window after a successful generation,
	// before local tools run. A nil checkpoint leaves ContextState unchanged.
	RecordUsage func(Usage) (json.RawMessage, error)
}

// ToolCallRepairOptions contains the options for repairing a tool call.
type ToolCallRepairOptions struct {
	OriginalToolCall ToolCallContent
	ValidationError  error
	AvailableTools   []AgentTool
	SystemPrompt     string
	Messages         []Message
}

type (
	// PrepareStepFunction defines a function that prepares a step in an agent execution.
	PrepareStepFunction = func(ctx context.Context, options PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error)

	// OnStepFinishedFunction defines a function that is called when a step finishes.
	OnStepFinishedFunction = func(step StepResult)

	// RepairToolCallFunction defines a function that repairs a tool call.
	RepairToolCallFunction = func(ctx context.Context, options ToolCallRepairOptions) (*ToolCallContent, error)
)

type agentSettings struct {
	systemPrompt     string
	maxOutputTokens  *int64
	temperature      *float64
	topP             *float64
	topK             *int64
	presencePenalty  *float64
	frequencyPenalty *float64
	headers          map[string]string
	userAgent        string
	providerOptions  ProviderOptions

	providerDefinedTools []ProviderDefinedTool
	tools                []AgentTool
	toolChoice           *ToolChoice
	maxRetries           *int
	maxSteps             int

	model LanguageModel

	stopWhen       []StopCondition
	prepareStep    PrepareStepFunction
	repairToolCall RepairToolCallFunction
	onRetry        OnRetryCallback
}

// AgentCall represents a call to an agent.
type AgentCall struct {
	Prompt           string     `json:"prompt"`
	Files            []FilePart `json:"files"`
	Messages         []Message  `json:"messages"`
	MaxOutputTokens  *int64
	Temperature      *float64    `json:"temperature"`
	TopP             *float64    `json:"top_p"`
	TopK             *int64      `json:"top_k"`
	PresencePenalty  *float64    `json:"presence_penalty"`
	FrequencyPenalty *float64    `json:"frequency_penalty"`
	ActiveTools      []string    `json:"active_tools"`
	ToolChoice       *ToolChoice `json:"tool_choice"`
	Headers          map[string]string
	ProviderOptions  ProviderOptions
	OnRetry          OnRetryCallback
	OnAuthRefresh    OnAuthRefreshFunc
	MaxRetries       *int

	// ModelProvider, when non-nil, is called on each retry attempt to
	// obtain the language model. This allows callers to swap in a
	// refreshed model after OnAuthRefresh rebuilds credentials. When
	// nil, the model captured at step preparation time is used.
	ModelProvider func() LanguageModel

	StopWhen       []StopCondition
	PrepareStep    PrepareStepFunction
	RepairToolCall RepairToolCallFunction
	AuthorizeTool  ToolAuthorizer
	OnToolCall     OnToolCallFunc
	OnToolOutput   OnToolOutputFunc
	OnToolResult   OnToolResultFunc
}

// Agent-level callbacks.
type (
	// OnAgentStartFunc is called when agent starts.
	OnAgentStartFunc func()

	// OnAgentFinishFunc is called when agent finishes.
	OnAgentFinishFunc func(result *AgentResult) error

	// OnStepStartFunc is called when a step starts.
	OnStepStartFunc func(stepNumber int) error

	// OnStepFinishFunc is called when a step finishes.
	OnStepFinishFunc func(stepResult StepResult) error

	// OnFinishFunc is called when entire agent completes.
	OnFinishFunc func(result *AgentResult)

	// OnErrorFunc is called when an error occurs.
	OnErrorFunc func(error)

	// OnAuthRefreshFunc is called when a stream fails with an authentication
	// error that the caller may be able to resolve (e.g. an expired SSO
	// session or OAuth token). The function should perform whatever credential
	// refresh is needed and return nil on success, in which case yuzu
	// retries the operation transparently. Returning an error surfaces the
	// original auth error to the caller without retry. Pair this with
	// ModelProvider to supply a rebuilt model carrying the refreshed
	// credentials on the retry attempt.
	OnAuthRefreshFunc func(ctx context.Context, err *ProviderError) error
)

// Stream part callbacks - called for each corresponding stream part type.
type (
	// OnChunkFunc is called for each stream part (catch-all).
	OnChunkFunc func(StreamPart) error

	// OnWarningsFunc is called for warnings.
	OnWarningsFunc func(warnings []CallWarning) error

	// OnTextStartFunc is called when text starts.
	OnTextStartFunc func(id string) error

	// OnTextDeltaFunc is called for text deltas.
	OnTextDeltaFunc func(id, text string) error

	// OnTextEndFunc is called when text ends.
	OnTextEndFunc func(id string) error

	// OnReasoningStartFunc is called when reasoning starts.
	OnReasoningStartFunc func(id string, reasoning ReasoningContent) error

	// OnReasoningDeltaFunc is called for reasoning deltas.
	OnReasoningDeltaFunc func(id, text string) error

	// OnReasoningEndFunc is called when reasoning ends.
	OnReasoningEndFunc func(id string, reasoning ReasoningContent) error

	// OnToolInputStartFunc is called when tool input starts.
	OnToolInputStartFunc func(id, toolName string) error

	// OnToolInputDeltaFunc is called for tool input deltas.
	OnToolInputDeltaFunc func(id, delta string) error

	// OnToolInputEndFunc is called when tool input ends.
	OnToolInputEndFunc func(id string) error

	// OnToolCallFunc is called when tool call is complete.
	OnToolCallFunc func(toolCall ToolCallContent) error

	// OnToolOutputFunc receives UTF-8 byte offsets per call. Concurrent calls can interleave.
	OnToolOutputFunc func(callID string, offset int64, chunk string) error

	// OnToolResultFunc is called when tool execution completes.
	OnToolResultFunc func(result ToolResultContent) error

	// OnSourceFunc is called for source references.
	OnSourceFunc func(source SourceContent) error

	// OnStreamFinishFunc is called when stream finishes.
	OnStreamFinishFunc func(usage Usage, finishReason FinishReason, providerMetadata ProviderMetadata) error
)

// AgentStreamCall represents a streaming call to an agent.
type AgentStreamCall struct {
	// CodeMode customizes per-run state and recovery. A nil value uses a fresh runtime.
	CodeMode *CodeMode `json:"-"`
	// BeforeFinish reviews a proposed final answer before any text is published or persisted.
	BeforeFinish FinishReview
	// ReviewNeeded enables finish review only for steps with outstanding work.
	ReviewNeeded     func() bool
	RestUntil        func() time.Time
	Prompt           string     `json:"prompt"`
	Files            []FilePart `json:"files"`
	Messages         []Message  `json:"messages"`
	MaxOutputTokens  *int64
	Temperature      *float64    `json:"temperature"`
	TopP             *float64    `json:"top_p"`
	TopK             *int64      `json:"top_k"`
	PresencePenalty  *float64    `json:"presence_penalty"`
	FrequencyPenalty *float64    `json:"frequency_penalty"`
	ActiveTools      []string    `json:"active_tools"`
	ToolChoice       *ToolChoice `json:"tool_choice"`
	Headers          map[string]string
	ProviderOptions  ProviderOptions
	OnRetry          OnRetryCallback
	OnAuthRefresh    OnAuthRefreshFunc
	MaxRetries       *int

	// ModelProvider, when non-nil, is called on each retry attempt to
	// obtain the language model. This allows callers to swap in a
	// refreshed model after OnAuthRefresh rebuilds credentials. When
	// nil, the model captured at step preparation time is used.
	ModelProvider func() LanguageModel

	StopWhen       []StopCondition
	PrepareStep    PrepareStepFunction
	RepairToolCall RepairToolCallFunction
	AuthorizeTool  ToolAuthorizer

	// CaptureInput samples host context when a Session accepts a user input.
	CaptureInput func(context.Context, Message) (json.RawMessage, error)
	// Steer is polled before each step and once more before the agent finishes.
	Steer func() []Message
	// FollowUp supplies additional messages at a final answer boundary.
	FollowUp func() []Message
	// A Session drains both queues atomically to preserve submission order.
	followUpDrainsSteering bool

	// Agent-level callbacks
	OnAgentStart  OnAgentStartFunc  // Called when agent starts
	OnAgentFinish OnAgentFinishFunc // Called when agent finishes
	// OnSuggestionSource receives the final model call for a host-initiated prediction.
	OnSuggestionSource func(*SuggestionSource)
	OnStepStart        OnStepStartFunc       // Called when a step starts
	OnStepFinish       OnStepFinishFunc      // Called when a step finishes
	OnHistory          func([]Message) error // Checkpoint an intentional history replacement.
	OnModelMessages    func([]Message) error // Checkpoint the model response before dispatch.
	OnContextState     func(json.RawMessage) error
	OnFinish           OnFinishFunc // Called when entire agent completes
	OnError            OnErrorFunc  // Called when an error occurs

	// OnStreamReset discards the current attempt's published chunks just
	// before a replacement request starts. If nil, an attempt can be replayed
	// until a callback receives output. OnChunk still receives error parts,
	// which alone do not require a reset. A reset failure stops the run.
	OnStreamReset func() error
	// OnModelError reports a terminal request or stream failure and whether
	// the model step can be replayed from its input without repeating a committed response.
	OnModelError func(err error, replayable bool)

	// Session and protocol adapters report the chunks they actually publish.
	chunkDelivery func(StreamPart) chunkDelivery

	// Stream part callbacks - called for each corresponding stream part type
	OnChunk     OnChunkFunc     // Called for each stream part (catch-all)
	OnWarnings  OnWarningsFunc  // Called for warnings
	OnTextStart OnTextStartFunc // Called when text starts
	// OnTextPreview observes a pending child reply before its final join.
	OnTextPreview    func(delta string) error
	OnTextDelta      OnTextDeltaFunc      // Called for text deltas
	OnTextEnd        OnTextEndFunc        // Called when text ends
	OnReasoningStart OnReasoningStartFunc // Called when reasoning starts
	OnReasoningDelta OnReasoningDeltaFunc // Called for reasoning deltas
	OnReasoningEnd   OnReasoningEndFunc   // Called when reasoning ends
	OnToolInputStart OnToolInputStartFunc // Called when tool input starts
	OnToolInputDelta OnToolInputDeltaFunc // Called for tool input deltas
	OnToolInputEnd   OnToolInputEndFunc   // Called when tool input ends
	OnToolCall       OnToolCallFunc       // Called when tool call is complete
	OnToolOutput     OnToolOutputFunc
	OnToolResult     OnToolResultFunc   // Called when tool execution completes
	OnSource         OnSourceFunc       // Called for source references
	OnStreamFinish   OnStreamFinishFunc // Called when stream finishes
}

// AgentResult represents the result of an agent execution.
type AgentResult struct {
	Steps []StepResult
	// Final response. When the last step is tool-only (no text content),
	// this is the response from the most recent step that contained text,
	// so callers always see meaningful output without walking Steps manually.
	Response   Response
	TotalUsage Usage
	Messages   []Message
}

// finalResponse picks the best Response from a slice of steps. It walks
// backwards to find the most recent step with non-blank text content. If no
// step has text content (e.g. all steps were tool calls), the last step's
// response is returned as-is.
func finalResponse(steps []StepResult) Response {
	for i := len(steps) - 1; i >= 0; i-- {
		if hasNonBlankText(steps[i].Content) {
			return steps[i].Response
		}
	}
	if len(steps) > 0 {
		return steps[len(steps)-1].Response
	}
	return Response{}
}

// hasNonBlankText reports whether content contains at least one text block
// with non-whitespace characters.
func hasNonBlankText(content ResponseContent) bool {
	for _, c := range content {
		if c.GetType() == ContentTypeText {
			if tc, ok := modelapi.AsContentType[TextContent](c); ok {
				if strings.TrimSpace(tc.Text) != "" {
					return true
				}
			}
		}
	}
	return false
}

// Agent represents an AI agent that can generate responses and stream responses.
type Agent interface {
	Generate(context.Context, AgentCall) (*AgentResult, error)
	Stream(context.Context, AgentStreamCall) (*AgentResult, error)
}

// AgentOption defines a function that configures agent settings.
type AgentOption = func(*agentSettings)

type agent struct {
	settings agentSettings
}

// NewAgent creates a new agent with the given language model and options.
func NewAgent(model LanguageModel, opts ...AgentOption) Agent {
	settings := agentSettings{model: model}
	for _, o := range opts {
		o(&settings)
	}
	return &agent{
		settings: settings,
	}
}

func (a *agent) prepareCall(call AgentCall) AgentCall {
	call.MaxOutputTokens = cmp.Or(call.MaxOutputTokens, a.settings.maxOutputTokens)
	call.Temperature = cmp.Or(call.Temperature, a.settings.temperature)
	call.TopP = cmp.Or(call.TopP, a.settings.topP)
	call.TopK = cmp.Or(call.TopK, a.settings.topK)
	call.PresencePenalty = cmp.Or(call.PresencePenalty, a.settings.presencePenalty)
	call.FrequencyPenalty = cmp.Or(call.FrequencyPenalty, a.settings.frequencyPenalty)
	call.MaxRetries = cmp.Or(call.MaxRetries, a.settings.maxRetries)
	call.ToolChoice = cmp.Or(call.ToolChoice, a.settings.toolChoice)

	if len(call.StopWhen) == 0 && len(a.settings.stopWhen) > 0 {
		call.StopWhen = a.settings.stopWhen
	}
	if call.PrepareStep == nil && a.settings.prepareStep != nil {
		call.PrepareStep = a.settings.prepareStep
	}
	if call.RepairToolCall == nil && a.settings.repairToolCall != nil {
		call.RepairToolCall = a.settings.repairToolCall
	}
	if call.OnRetry == nil && a.settings.onRetry != nil {
		call.OnRetry = a.settings.onRetry
	}

	call.ProviderOptions = modelapi.MergeProviderOptions(a.settings.providerOptions, call.ProviderOptions)

	headers := map[string]string{}

	if a.settings.headers != nil {
		maps.Copy(headers, a.settings.headers)
	}
	if call.Headers != nil {
		maps.Copy(headers, call.Headers)
	}
	call.Headers = headers

	return call
}

// Generate implements Agent.
func (a *agent) Generate(ctx context.Context, opts AgentCall) (*AgentResult, error) {
	return a.run(ctx, AgentStreamCall{
		Prompt: opts.Prompt, Files: opts.Files, Messages: opts.Messages,
		MaxOutputTokens: opts.MaxOutputTokens, Temperature: opts.Temperature, TopP: opts.TopP, TopK: opts.TopK,
		PresencePenalty: opts.PresencePenalty, FrequencyPenalty: opts.FrequencyPenalty,
		ActiveTools: opts.ActiveTools, ToolChoice: opts.ToolChoice, Headers: opts.Headers, ProviderOptions: opts.ProviderOptions,
		MaxRetries: opts.MaxRetries, OnRetry: opts.OnRetry, OnAuthRefresh: opts.OnAuthRefresh,
		ModelProvider: opts.ModelProvider, StopWhen: opts.StopWhen, PrepareStep: opts.PrepareStep,
		RepairToolCall: opts.RepairToolCall, AuthorizeTool: opts.AuthorizeTool,
		OnToolCall: opts.OnToolCall, OnToolOutput: opts.OnToolOutput, OnToolResult: opts.OnToolResult,
	}, true)
}

func isStopConditionMet(conditions []StopCondition, steps []StepResult) bool {
	if len(conditions) == 0 {
		return false
	}

	for _, condition := range conditions {
		if condition(steps) {
			return true
		}
	}
	return false
}

func hasStopTurn(results []ToolResultContent) bool {
	for _, r := range results {
		if r.StopTurn {
			return true
		}
	}
	return false
}

func toResponseMessages(content []Content) []Message {
	var assistantParts []MessagePart
	var toolParts []MessagePart

	for _, c := range content {
		switch c.GetType() {
		case ContentTypeText:
			text, ok := modelapi.AsContentType[TextContent](c)
			if !ok {
				continue
			}
			assistantParts = append(assistantParts, TextPart{
				Text: text.Text, Phase: text.ProviderMetadata.Phase,
			})
		case ContentTypeReasoning:
			reasoning, ok := modelapi.AsContentType[ReasoningContent](c)
			if !ok {
				continue
			}
			assistantParts = append(assistantParts, ReasoningPart{
				Text: cmp.Or(reasoning.ProviderMetadata.ReasoningText, reasoning.Text), ItemID: reasoning.ProviderMetadata.ReasoningItemID,
				Encrypted: reasoning.ProviderMetadata.EncryptedReasoning,
			})
		case ContentTypeToolCall:
			toolCall, ok := modelapi.AsContentType[ToolCallContent](c)
			if !ok {
				continue
			}
			assistantParts = append(assistantParts, ToolCallPart{
				ToolCallID:       toolCall.ToolCallID,
				ToolName:         toolCall.ToolName,
				Input:            toolCall.Input,
				ProviderExecuted: toolCall.ProviderExecuted,
			})
		case ContentTypeFile:
			file, ok := modelapi.AsContentType[FileContent](c)
			if !ok {
				continue
			}
			assistantParts = append(assistantParts, FilePart{
				Data:      file.Data,
				MediaType: file.MediaType,
			})
		case ContentTypeSource:
			// Sources are metadata about references used to generate the response.
			// They don't need to be included in the conversation messages.
			continue
		case ContentTypeToolResult:
			result, ok := modelapi.AsContentType[ToolResultContent](c)
			if !ok {
				continue
			}
			resultPart := ToolResultPart{
				ToolCallID:       result.ToolCallID,
				Output:           result.Result,
				ProviderExecuted: result.ProviderExecuted,
				ClientMetadata:   result.ClientMetadata,
			}
			if result.ProviderExecuted {
				// Provider-executed tool results (e.g. web search)
				// belong in the assistant message alongside the
				// server_tool_use block that produced them.
				assistantParts = append(assistantParts, resultPart)
			} else {
				toolParts = append(toolParts, resultPart)
			}
		}
	}

	var messages []Message
	if len(assistantParts) > 0 {
		messages = append(messages, Message{
			Role:    MessageRoleAssistant,
			Content: assistantParts,
		})
	}
	if len(toolParts) > 0 {
		messages = append(messages, Message{
			Role:    MessageRoleTool,
			Content: toolParts,
		})
	}
	return messages
}

func (a *agent) dispatchTool(ctx context.Context, toolMap map[string]AgentTool, toolCall ToolCallContent, authorize ToolAuthorizer, raw *ToolResponse) ToolResultContent {
	result := ToolResultContent{
		ToolCallID:       toolCall.ToolCallID,
		ToolName:         toolCall.ToolName,
		ProviderExecuted: false,
	}

	// Skip invalid tool calls - create error result (not critical)
	if toolCall.Invalid {
		result.Result = ToolResultOutputContentError{
			Error: toolCall.ValidationError,
		}
		return result
	}

	tool, ok := toolMap[toolCall.ToolName]
	if !ok {
		result.Result = ToolResultOutputContentError{
			Error: errors.New("tool not found: " + toolCall.ToolName),
		}
		return result
	}

	call := ToolCall{ID: toolCall.ToolCallID, Name: toolCall.ToolName, Input: toolCall.Input}
	info := tool.Info()
	_, wrapper := tool.(scriptTool)
	if authorize != nil && !wrapper {
		if err := authorize(ctx, info, call); err != nil {
			result.Result = ToolResultOutputContentError{Error: err}
			return result
		}
	}
	if err := ctx.Err(); err != nil {
		result.Result = ToolResultOutputContentError{Error: err}
		return result
	}
	timeout := info.Timeout
	if timeout <= 0 {
		timeout = ToolLimitsFrom(ctx).Timeout
	}
	// A routed tool can need a longer deadline for the selected backend.
	if timed, ok := tool.(interface{ CallTimeout(ToolCall) time.Duration }); ok {
		timeout = max(timeout, timed.CallTimeout(call))
	}
	ctx = transferidle.WithOwner(ctx)
	toolCtx, cancel := ctx, context.CancelFunc(func() {})
	if info.TaskWait {
		toolCtx, cancel = context.WithTimeoutCause(ctx, ToolLimitsFrom(ctx).TaskWait, ErrWaitTimeout)
	} else if !info.ManagesTimeout && (!wrapper || info.Name != "codemode") {
		toolCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	toolResult, err := runToolSafely(toolCtx, tool.Run, call)
	if err != nil {
		result.Result = ToolResultOutputContentError{
			Error: err,
		}
		result.ClientMetadata = toolResult.Metadata
		result.StopTurn = toolResult.StopTurn
		return result
	}
	if !toolResult.Paged || !ToolLimitsFrom(ctx).FitsBatch(len(toolResult.Content)) && !isOutputContinuation(toolCall) {
		toolResult = PageToolResult(ctx, toolResult)
	}

	if raw != nil {
		*raw = toolResult
	}
	result.OriginalOutput = toolResult.OriginalOutput
	result.ClientMetadata = toolResult.Metadata
	result.StopTurn = toolResult.StopTurn
	if toolResult.IsError {
		result.Result = ToolResultOutputContentError{
			Error: errors.New(toolResult.Content),
		}
	} else if toolResult.Type == "image" || toolResult.Type == "media" {
		media := ToolResultOutputContentMedia{
			Data:         base64.StdEncoding.EncodeToString(toolResult.Data),
			MediaType:    toolResult.MediaType,
			Text:         toolResult.Content,
			ImageOffsets: toolResult.ImageOffsets,
		}
		for _, image := range toolResult.AdditionalImages {
			media.AdditionalImages = append(media.AdditionalImages, modelapi.ToolImage{
				Data: base64.StdEncoding.EncodeToString(image.Data), MediaType: image.MediaType,
			})
		}
		result.Result = media
	} else {
		result.Result = ToolResultOutputContentText{
			Text: toolResult.Content,
		}
	}
	return result
}

// runToolSafely invokes a tool's run function and converts any panic into a
// failed tool result. Tool implementations run on goroutines spawned by the
// agent's step processor where an unrecovered panic would crash the entire
// host process, so this boundary is the last line of defense. The panic
// value is captured in the returned error.
func runToolSafely(ctx context.Context, runTool func(ctx context.Context, call ToolCall) (ToolResponse, error), call ToolCall) (toolResult ToolResponse, err error) {
	defer func() {
		if r := recover(); r != nil {
			toolResult = NewTextErrorResponse(fmt.Sprintf("tool %q panicked", call.Name))
			err = nil
		}
	}()
	return runTool(ctx, call)
}

// Stream implements Agent.
func (a *agent) Stream(ctx context.Context, opts AgentStreamCall) (*AgentResult, error) {
	return a.run(ctx, opts, false)
}

func (a *agent) run(ctx context.Context, opts AgentStreamCall, generate bool) (final *AgentResult, failure error) {
	// Convert AgentStreamCall to AgentCall for preparation
	call := AgentCall{
		Prompt:           opts.Prompt,
		Files:            opts.Files,
		Messages:         opts.Messages,
		MaxOutputTokens:  opts.MaxOutputTokens,
		Temperature:      opts.Temperature,
		TopP:             opts.TopP,
		TopK:             opts.TopK,
		PresencePenalty:  opts.PresencePenalty,
		FrequencyPenalty: opts.FrequencyPenalty,
		ActiveTools:      opts.ActiveTools,
		ToolChoice:       opts.ToolChoice,
		Headers:          opts.Headers,
		ProviderOptions:  opts.ProviderOptions,
		MaxRetries:       opts.MaxRetries,
		OnRetry:          opts.OnRetry,
		OnAuthRefresh:    opts.OnAuthRefresh,
		ModelProvider:    opts.ModelProvider,
		StopWhen:         opts.StopWhen,
		PrepareStep:      opts.PrepareStep,
		RepairToolCall:   opts.RepairToolCall,
	}

	call = a.prepareCall(call)

	initialPrompt, err := a.createPrompt(a.settings.systemPrompt, call.Prompt, call.Messages, call.Files...)
	if err != nil {
		return nil, err
	}

	if opts.CodeMode == nil {
		opts.CodeMode = &CodeMode{}
	}
	if err := opts.CodeMode.load(initialPrompt); err != nil {
		return nil, err
	}
	var responseMessages []Message
	var steps []StepResult
	var totalUsage Usage
	var contextState json.RawMessage
	checkpointContext := func(history []Message, state json.RawMessage) error {
		if state != nil && !json.Valid(state) {
			return errors.New("invalid host context state")
		}
		if history != nil {
			initialPrompt, responseMessages = slices.Clone(history), nil
			if opts.OnHistory != nil {
				if err := opts.OnHistory(initialPrompt); err != nil {
					return err
				}
			}
		}
		if state == nil {
			return nil
		}
		contextState = slices.Clone(state)
		if opts.OnContextState != nil {
			return opts.OnContextState(slices.Clone(contextState))
		}
		return nil
	}
	stepCleanup := func() {}

	// Start agent stream
	if opts.OnAgentStart != nil {
		opts.OnAgentStart()
	}

	defer func() {
		stepCleanup()
		if failure != nil && opts.OnError != nil {
			opts.OnError(failure)
		}
	}()
	var recoveryCause error
	var suggestion *SuggestionSource
	for {
		stepNumber := len(steps)
		stepCleanup()
		stepCleanup = func() {}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if a.settings.maxSteps > 0 && stepNumber >= a.settings.maxSteps {
			return &AgentResult{Steps: steps, Response: finalResponse(steps), TotalUsage: totalUsage, Messages: append(initialPrompt, responseMessages...)}, fmt.Errorf("agent step limit reached")
		}
		if recoveryCause == nil && opts.Steer != nil {
			responseMessages = append(responseMessages, opts.Steer()...)
		}
		stepInputMessages := append(slices.Clone(initialPrompt), responseMessages...)
		stepCtx := ctx
		stepModel := a.settings.model
		stepSystemPrompt := a.settings.systemPrompt
		stepActiveTools := call.ActiveTools
		stepToolChoice := ToolChoiceAuto
		if call.ToolChoice != nil {
			stepToolChoice = *call.ToolChoice
		}
		var disableAllTools, disableHandoff bool
		var limits recoveryLimits
		var compacted bool
		var recordUsage func(Usage) (json.RawMessage, error)
		stepOptions := call.ProviderOptions
		stepTools := callableTools(a.settings.tools, stepActiveTools, false)
		// Apply step preparation if provided
		if call.PrepareStep != nil {
			updatedCtx, prepared, err := call.PrepareStep(ctx, PrepareStepFunctionOptions{
				Model:          stepModel,
				Tools:          slices.Clone(stepTools),
				Steps:          steps,
				StepNumber:     stepNumber,
				RecoverContext: recoveryCause != nil,
				MaxRetries:     call.MaxRetries,
				Messages:       stepInputMessages,
				ContextState:   slices.Clone(contextState),
			})
			if recoveryCause != nil && (err != nil || prepared.History == nil) {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if isAbortError(err) {
					return nil, err
				}
				// Retain the original rejection when no replacement could be
				// prepared, without losing the underlying compaction failure.
				if err != nil {
					recoveryCause = errors.Join(recoveryCause, err)
				}
				if opts.OnModelError != nil {
					opts.OnModelError(recoveryCause, true)
				}
				return nil, recoveryCause
			}
			if err != nil {
				return nil, err
			}
			compacted = prepared.Compacted
			limits = recoveryLimits{window: prepared.ContextWindow, output: prepared.MaxOutputTokens}
			recordUsage = prepared.RecordUsage
			if call.MaxOutputTokens != nil && *call.MaxOutputTokens > 0 {
				limits.output = *call.MaxOutputTokens
			}

			if updatedCtx != nil {
				var cancel context.CancelFunc
				stepCtx, cancel = context.WithCancel(updatedCtx)
				stop := context.AfterFunc(ctx, cancel)
				stepCleanup = func() {
					stop()
					cancel()
				}
			}

			if err := checkpointContext(prepared.History, prepared.ContextState); err != nil {
				return nil, err
			}
			if prepared.History != nil {
				stepInputMessages = slices.Clone(initialPrompt)
			}
			if prepared.Messages != nil {
				stepInputMessages = prepared.Messages
			}
			if prepared.Model != nil {
				stepModel = prepared.Model
			}
			if prepared.System != nil {
				stepSystemPrompt = *prepared.System
			}
			if prepared.ToolChoice != nil {
				stepToolChoice = *prepared.ToolChoice
			}
			if prepared.ActiveTools != nil {
				stepActiveTools = prepared.ActiveTools
			}
			disableAllTools = prepared.DisableAllTools
			disableHandoff = prepared.DisableHandoff
			if prepared.ReasoningEffort != nil {
				stepOptions.ReasoningEffort = prepared.ReasoningEffort
				if *prepared.ReasoningEffort == "" {
					stepOptions.ReasoningEffort = nil
				}
			}
			if prepared.Tools != nil || prepared.ActiveTools != nil || disableAllTools {
				items := prepared.Tools
				if items == nil {
					items = a.settings.tools
				}
				stepTools = callableTools(items, stepActiveTools, disableAllTools)
			}
		}

		if stepSystemPrompt != a.settings.systemPrompt {
			if len(stepInputMessages) > 0 && stepInputMessages[0].Role == MessageRoleSystem {
				stepInputMessages = slices.Clone(stepInputMessages[1:])
			}
			if stepSystemPrompt != "" {
				stepInputMessages = append([]Message{NewSystemMessage(stepSystemPrompt)}, stepInputMessages...)
			}
		}
		stepInputMessages = HandoffMessages(stepInputMessages)
		var scriptTools []Tool
		if opts.CodeMode.resume != nil && disableAllTools {
			return nil, fmt.Errorf("%w: the pending script cannot resume without tool access", ErrScriptInterrupted)
		}
		if CodeModeAvailable(stepTools) || opts.CodeMode.resume != nil {
			switch stepToolChoice {
			case "", ToolChoiceAuto, modelapi.ToolChoiceNone, modelapi.ToolChoiceRequired:
			default:
				name := string(stepToolChoice)
				if ScriptNamespace(name) != "" && slices.ContainsFunc(stepTools, func(t AgentTool) bool { return t.Info().Name == name }) {
					return nil, fmt.Errorf("tool %q is only available inside codemode: select codemode as the tool choice", name)
				}
			}
			scriptTools = prepareTools(stepTools, nil, nil)
			stepTools = opts.CodeMode.tools(a, stepTools, opts, disableHandoff)
		}
		providerTools := a.settings.providerDefinedTools
		if disableAllTools {
			providerTools = nil
		}
		preparedTools := prepareTools(stepTools, providerTools, stepActiveTools)

		// Start step stream
		if recoveryCause == nil && opts.OnStepStart != nil {
			if err := opts.OnStepStart(stepNumber); err != nil {
				return nil, err
			}
		}
		// Create streaming call
		streamCall := Call{
			Prompt:           stepInputMessages,
			MaxOutputTokens:  call.MaxOutputTokens,
			Temperature:      call.Temperature,
			TopP:             call.TopP,
			TopK:             call.TopK,
			PresencePenalty:  call.PresencePenalty,
			FrequencyPenalty: call.FrequencyPenalty,
			Tools:            preparedTools,
			ScriptTools:      scriptTools,
			ToolChoice:       &stepToolChoice,
			UserAgent:        a.settings.userAgent,
			Headers:          call.Headers,
			ProviderOptions:  stepOptions,
		}

		retryOptions := DefaultRetryOptions()
		retryOptions.MaxRetries = 0
		if call.MaxRetries != nil {
			retryOptions.MaxRetries = min(5, max(0, *call.MaxRetries))
		}
		retryOptions.OnAuthRefresh = call.OnAuthRefresh
		retryOptions.OnRetry = func(err *ProviderError, delay time.Duration) {
			// An opaque model alias may only reveal this requirement on fallback.
			if err != nil && modelapi.IsMissingReasoning(err.StatusCode, err.Code, err.Message) {
				streamCall.ProviderOptions.ReplayReasoning = true
			}
			if call.OnRetry != nil {
				call.OnRetry(err, delay)
			}
		}
		retry := RetryWithExponentialBackoffRespectingRetryHeaders[*streamAttempt](retryOptions)
		var needsReset bool
		stepOpts := opts
		if opts.ReviewNeeded != nil && !opts.ReviewNeeded() {
			stepOpts.BeforeFinish = nil
		}
		resuming := opts.CodeMode.attempt()
		var route *modelapi.SuggestionRequest
		attempt, err := retry(stepCtx, func() (*streamAttempt, error) {
			if resuming != nil {
				return resuming, nil
			}
			if err := stepCtx.Err(); err != nil {
				return nil, err
			}
			if call.ModelProvider != nil {
				stepModel = call.ModelProvider()
			}
			if stepModel == nil {
				return nil, errors.New("agent model is required")
			}
			modelCtx := stepCtx
			if opts.OnSuggestionSource != nil {
				route = &modelapi.SuggestionRequest{}
				modelCtx = modelapi.WithSuggestionRequest(stepCtx, route)
			}
			var stream StreamResponse
			if generate {
				response, err := stepModel.Generate(modelCtx, streamCall)
				if err != nil {
					return nil, err
				}
				if response == nil {
					return nil, errors.New("model returned no response")
				}
				stream = responseStream(response)
			} else {
				if needsReset {
					if err := opts.OnStreamReset(); err != nil {
						return &streamAttempt{terminalErr: err}, nil
					}
					needsReset = false
				}
				var err error
				stream, err = stepModel.Stream(modelCtx, streamCall)
				if err != nil {
					return nil, normalizeStreamError(err)
				}
			}
			if stream == nil {
				return nil, errors.New("model returned no stream")
			}

			attempt := &streamAttempt{limits: limits}
			err := attempt.read(stepCtx, stream, stepOpts)
			if attempt.canReplay {
				needsReset = attempt.published
				return nil, err
			}
			attempt.terminalErr = err
			return attempt, nil
		})
		if err == nil && attempt.retryLength && attempt.terminalErr == nil {
			err = ErrOutputTruncated
			needsReset = attempt.published
			totalUsage = addUsage(totalUsage, attempt.response.Usage)
		}
		if err != nil {
			if recoveryCause == nil && !compacted && stepCtx.Err() == nil && limits.recoverable(err) {
				if needsReset {
					if resetErr := opts.OnStreamReset(); resetErr != nil {
						return nil, resetErr
					}
				}
				recoveryCause = err
				continue
			}
			if opts.OnModelError != nil && stepCtx.Err() == nil {
				opts.OnModelError(err, true)
			}
			return nil, err
		}
		if attempt.terminalErr != nil {
			if opts.OnModelError != nil && stepCtx.Err() == nil {
				opts.OnModelError(attempt.terminalErr, false)
			}
			return nil, attempt.terminalErr
		}
		if stepOpts.BeforeFinish != nil && resuming == nil {
			if err := attempt.review(stepCtx, stepOpts, append(slices.Clone(initialPrompt), responseMessages...)); err != nil {
				return nil, err
			}
		}
		reason := attempt.response.FinishReason
		if recordUsage != nil && resuming == nil && (reason == FinishReasonStop || reason == FinishReasonToolCalls) {
			state, err := recordUsage(attempt.response.Usage)
			if err != nil {
				return nil, err
			}
			if err := checkpointContext(nil, state); err != nil {
				return nil, err
			}
		}
		truncated := attempt.response.FinishReason == FinishReasonLength
		result, err := a.completeStep(stepCtx, attempt, opts, stepTools, stepInputMessages, stepSystemPrompt)
		if err != nil {
			return nil, err
		}

		if err := opts.CodeMode.checkpointSubagents(result.StepResult.Messages); err != nil {
			return nil, err
		}
		steps = append(steps, result.StepResult)
		recoveryCause = nil
		totalUsage = addUsage(totalUsage, result.StepResult.Usage)

		// Call step finished callback
		if opts.OnStepFinish != nil {
			if err := opts.OnStepFinish(result.StepResult); err != nil {
				return nil, err
			}
		}

		// Add step messages to response messages
		responseMessages = append(responseMessages, result.StepResult.Messages...)

		// Check stop conditions
		shouldStop := isStopConditionMet(call.StopWhen, steps)
		if shouldStop || result.StepResult.FinishReason == FinishReasonLength {
			// A stop condition can prevent the requested redraft from ever running.
			if truncated {
				steps[len(steps)-1].FinishReason = FinishReasonLength
			}
		} else if result.ShouldContinue {
			continue
		} else {
			var next []Message
			if opts.Steer != nil && !opts.followUpDrainsSteering {
				next = append(next, opts.Steer()...)
			}
			if opts.FollowUp != nil {
				next = append(next, opts.FollowUp()...)
			}
			if len(next) != 0 {
				responseMessages = append(responseMessages, next...)
				continue
			}
		}
		if route != nil &&
			(result.StepResult.FinishReason == FinishReasonStop || result.StepResult.FinishReason == FinishReasonToolCalls) {
			suggestion = newSuggestionSource(stepModel, streamCall, result.StepResult.Messages, route.Route)
		}
		break
	}

	// Finish agent stream
	agentResult := &AgentResult{
		Steps:      steps,
		Response:   finalResponse(steps),
		TotalUsage: totalUsage,
		Messages:   append(initialPrompt, responseMessages...),
	}

	if opts.OnFinish != nil {
		opts.OnFinish(agentResult)
	}

	if opts.OnAgentFinish != nil {
		if err := opts.OnAgentFinish(agentResult); err != nil {
			return agentResult, err
		}
	}
	if suggestion != nil {
		opts.OnSuggestionSource(suggestion)
	}

	return agentResult, nil
}

// Local tools were filtered before wrapping. Provider tools retain their own names.
func prepareTools(tools []AgentTool, providerDefinedTools []ProviderDefinedTool, activeTools []string) []Tool {
	preparedTools := make([]Tool, 0, len(tools)+len(providerDefinedTools))
	for _, tool := range tools {
		info := toolDefinition(tool)
		preparedTools = append(preparedTools, FunctionTool{
			Name:            info.Name,
			Description:     info.Description,
			InputSchema:     info.InputSchema,
			OutputSchema:    info.OutputSchema,
			ProviderOptions: tool.ProviderOptions(),
		})
	}
	for _, tool := range providerDefinedTools {
		if activeTools != nil && !slices.Contains(activeTools, tool.GetName()) {
			continue
		}
		preparedTools = append(preparedTools, tool)
	}
	return preparedTools
}

// validateAndRepairToolCall validates a tool call and attempts repair if validation fails.
func (a *agent) validateAndRepairToolCall(ctx context.Context, toolCall ToolCallContent, availableTools []AgentTool, systemPrompt string, messages []Message, repairFunc RepairToolCallFunction) ToolCallContent {
	err := a.validateToolCall(toolCall, availableTools)
	if err == nil {
		return toolCall
	}
	for _, tool := range availableTools {
		info := tool.Info()
		if info.Name != toolCall.ToolName {
			continue
		}
		names := slices.Sorted(maps.Keys(info.Parameters))
		err = fmt.Errorf("%s: invalid arguments: %w\nAllowed fields: %s. Required: %s. Use the tool schema; no arguments were executed", info.Name, err, strings.Join(names, ", "), strings.Join(info.Required, ", "))
		break
	}
	if repairFunc != nil {
		repaired, repairErr := repairFunc(ctx, ToolCallRepairOptions{
			OriginalToolCall: toolCall,
			ValidationError:  err,
			AvailableTools:   availableTools,
			SystemPrompt:     systemPrompt,
			Messages:         messages,
		})
		if repairErr == nil && repaired != nil {
			candidate := toolCall
			candidate.ToolName, candidate.Input = repaired.ToolName, repaired.Input
			if validationErr := a.validateToolCall(candidate, availableTools); validationErr == nil {
				return candidate
			}
		}
	}
	toolCall.Invalid = true
	toolCall.ValidationError = err
	return toolCall
}

// validateToolCall validates a tool call against available tools and their schemas.
func (a *agent) validateToolCall(toolCall ToolCallContent, availableTools []AgentTool) error {
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(toolCall.Input), &input); err != nil {
		return fmt.Errorf("tool arguments must be a JSON object: %w", err)
	}
	if input == nil {
		return errors.New("tool arguments must be a JSON object")
	}

	var tool AgentTool
	for _, t := range availableTools {
		if t.Info().Name == toolCall.ToolName {
			tool = t
			break
		}
	}

	if tool == nil {
		names := make([]string, 0, len(availableTools))
		for _, t := range availableTools {
			if script, ok := t.(scriptTool); ok && script.callable[toolCall.ToolName] != nil {
				return fmt.Errorf("call %s from a codemode script using await tools.%s(args)", toolCall.ToolName, codemode.Identifier(toolCall.ToolName))
			}
			names = append(names, t.Info().Name)
		}
		return fmt.Errorf("tool not found: %s. Available tools: %s", toolCall.ToolName, strings.Join(names, ", "))
	}

	// Basic schema validation (check required fields)
	// TODO: more robust schema validation using JSON Schema or similar
	toolInfo := tool.Info()
	for _, required := range toolInfo.Required {
		if _, exists := input[required]; !exists {
			return fmt.Errorf("%s: missing required parameter: %s", toolInfo.Name, required)
		}
	}
	return nil
}

func (a *agent) createPrompt(system, prompt string, messages []Message, files ...FilePart) (Prompt, error) {
	// A file-only submission is a new user message; otherwise require conversation input.
	if prompt == "" && len(files) == 0 {
		if len(messages) < 1 {
			return nil, &Error{
				Title:   "invalid argument",
				Message: "prompt can't be empty when there are no messages",
			}
		}

		switch messages[len(messages)-1].Role {
		case MessageRoleUser, MessageRoleTool:
		default:
			return nil, &Error{
				Title:   "invalid argument",
				Message: "prompt can't be empty when the last message is not a user or tool message",
			}
		}
	}

	var preparedPrompt Prompt

	if system != "" {
		preparedPrompt = append(preparedPrompt, NewSystemMessage(system))
	}
	preparedPrompt = append(preparedPrompt, messages...)
	if prompt != "" || len(files) > 0 {
		preparedPrompt = append(preparedPrompt, NewUserMessage(prompt, files...))
	}
	return preparedPrompt, nil
}

// WithSystemPrompt sets the system prompt for the agent.
func WithSystemPrompt(prompt string) AgentOption {
	return func(s *agentSettings) {
		s.systemPrompt = prompt
	}
}

// WithMaxOutputTokens sets the maximum output tokens for the agent.
func WithMaxOutputTokens(tokens int64) AgentOption {
	return func(s *agentSettings) {
		s.maxOutputTokens = &tokens
	}
}

// WithTemperature sets the temperature for the agent.
func WithTemperature(temp float64) AgentOption {
	return func(s *agentSettings) {
		s.temperature = &temp
	}
}

// WithTopP sets the top-p value for the agent.
func WithTopP(topP float64) AgentOption {
	return func(s *agentSettings) {
		s.topP = &topP
	}
}

// WithTopK sets the top-k value for the agent.
func WithTopK(topK int64) AgentOption {
	return func(s *agentSettings) {
		s.topK = &topK
	}
}

// WithPresencePenalty sets the presence penalty for the agent.
func WithPresencePenalty(penalty float64) AgentOption {
	return func(s *agentSettings) {
		s.presencePenalty = &penalty
	}
}

// WithFrequencyPenalty sets the frequency penalty for the agent.
func WithFrequencyPenalty(penalty float64) AgentOption {
	return func(s *agentSettings) {
		s.frequencyPenalty = &penalty
	}
}

// WithTools sets the tools for the agent.
func WithTools(tools ...AgentTool) AgentOption {
	return func(s *agentSettings) {
		s.tools = append(s.tools, tools...)
	}
}

// WithProviderDefinedTools registers tools executed by the provider.
// Use WithTools for all locally executed tools.
func WithProviderDefinedTools(tools ...ProviderDefinedTool) AgentOption {
	return func(s *agentSettings) {
		s.providerDefinedTools = append(s.providerDefinedTools, tools...)
	}
}

// WithToolChoice sets the default tool choice for the agent. It is overridden
// by the ToolChoice on a specific call, and by PrepareStep at the step level.
func WithToolChoice(choice ToolChoice) AgentOption {
	return func(s *agentSettings) {
		s.toolChoice = &choice
	}
}

// WithStopConditions sets the stop conditions for the agent.
func WithStopConditions(conditions ...StopCondition) AgentOption {
	return func(s *agentSettings) {
		s.stopWhen = append(s.stopWhen, conditions...)
	}
}

// WithPrepareStep sets the prepare step function for the agent.
func WithPrepareStep(fn PrepareStepFunction) AgentOption {
	return func(s *agentSettings) {
		s.prepareStep = fn
	}
}

// WithRepairToolCall sets the repair tool call function for the agent.
func WithRepairToolCall(fn RepairToolCallFunction) AgentOption {
	return func(s *agentSettings) {
		s.repairToolCall = fn
	}
}

// WithMaxRetries sets the maximum number of retries for the agent.
func WithMaxRetries(maxRetries int) AgentOption {
	return func(s *agentSettings) {
		s.maxRetries = &maxRetries
	}
}

// WithMaxSteps sets the maximum number of model requests in a run.
// The default and zero allow a run to continue without a step limit.
func WithMaxSteps(steps int) AgentOption {
	return func(settings *agentSettings) {
		if steps >= 0 {
			settings.maxSteps = steps
		}
	}
}

// WithOnRetry sets the retry callback for the agent.
func WithOnRetry(callback OnRetryCallback) AgentOption {
	return func(s *agentSettings) {
		s.onRetry = callback
	}
}

// A tool call keeps its stream position until a complete response can be dispatched.
type rawToolCall struct {
	contentIndex int
	toolCall     ToolCallContent
}

type streamAttempt struct {
	limits       recoveryLimits
	retryLength  bool
	deferred     []StreamPart
	feedback     string
	replacement  string
	response     Response
	rawToolCalls []rawToolCall
	published    bool
	committed    bool
	providerTool bool
	canReplay    bool
	terminalErr  error
}

type chunkDelivery int

const (
	chunkUnseen chunkDelivery = iota
	chunkPublished
	chunkCommitted // Forwarded to an append-only consumer.
)

func (call AgentStreamCall) deliveredChunk(part StreamPart) chunkDelivery {
	if call.OnChunk == nil || part.Type == StreamPartTypeError {
		return chunkUnseen
	}
	if call.chunkDelivery != nil {
		return call.chunkDelivery(part)
	}
	return chunkPublished
}

func (attempt *streamAttempt) read(ctx context.Context, stream StreamResponse, opts AgentStreamCall) error {
	var stepContent []Content
	var stepUsage Usage
	stepFinishReason := FinishReasonUnknown
	var stepWarnings []CallWarning
	var stepProviderMetadata ProviderMetadata

	type streamText struct {
		text    strings.Builder
		options ProviderMetadata
	}
	activeTextContent := make(map[string]*streamText)
	activeReasoningContent := make(map[string]*streamText)

	seenFinish := false
	for part := range stream {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Discard a recoverable length finish before any observer commits it.
		if part.Type == StreamPartTypeFinish && part.FinishReason == FinishReasonLength &&
			!part.ProviderExecuted && attempt.replayable(opts) && attempt.limits.earlyLength(part.Usage) {
			attempt.retryLength = true
			attempt.response.Usage = part.Usage
			return nil
		}
		if part.ProviderExecuted || part.Type == StreamPartTypeFinish {
			attempt.committed = true
			attempt.providerTool = attempt.providerTool || part.ProviderExecuted
		}
		if opts.BeforeFinish != nil && deferredPart(part) {
			attempt.deferred = append(attempt.deferred, part)
		} else if opts.OnChunk != nil {
			if err := opts.OnChunk(part); err != nil {
				return err
			}
			delivery := opts.deliveredChunk(part)
			attempt.published = attempt.published || delivery >= chunkPublished
			attempt.committed = attempt.committed || delivery == chunkCommitted
		}

		switch part.Type {
		case StreamPartTypeWarnings:
			stepWarnings = append(stepWarnings, part.Warnings...)
			if opts.OnWarnings != nil {
				attempt.published = true
				err := opts.OnWarnings(part.Warnings)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeTextStart:
			activeTextContent[part.ID] = &streamText{options: part.ProviderMetadata}
			if opts.BeforeFinish == nil && opts.OnTextStart != nil {
				attempt.published = true
				err := opts.OnTextStart(part.ID)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeTextDelta:
			if active := activeTextContent[part.ID]; active != nil {
				active.text.WriteString(part.Delta)
			}
			if opts.BeforeFinish != nil && opts.OnTextPreview != nil {
				attempt.published = true
				if err := opts.OnTextPreview(part.Delta); err != nil {
					return err
				}
			}
			if opts.BeforeFinish == nil && opts.OnTextDelta != nil {
				attempt.published = true
				err := opts.OnTextDelta(part.ID, part.Delta)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeTextEnd:
			if active := activeTextContent[part.ID]; active != nil {
				part.ProviderMetadata.Phase = cmp.Or(part.ProviderMetadata.Phase, active.options.Phase)
				stepContent = append(stepContent, TextContent{Text: active.text.String(), ProviderMetadata: part.ProviderMetadata})
				delete(activeTextContent, part.ID)
			}
			if opts.BeforeFinish == nil && opts.OnTextEnd != nil {
				attempt.published = true
				err := opts.OnTextEnd(part.ID)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeReasoningStart:
			active := &streamText{options: part.ProviderMetadata}
			active.text.WriteString(part.Delta)
			activeReasoningContent[part.ID] = active
			if opts.OnReasoningStart != nil {
				attempt.published = true
				content := ReasoningContent{
					Text:             part.Delta,
					ProviderMetadata: part.ProviderMetadata,
				}
				err := opts.OnReasoningStart(part.ID, content)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeReasoningDelta:
			if active := activeReasoningContent[part.ID]; active != nil {
				active.text.WriteString(part.Delta)
				if !part.ProviderMetadata.IsZero() {
					active.options = part.ProviderMetadata
				}
			}
			if opts.OnReasoningDelta != nil {
				attempt.published = true
				err := opts.OnReasoningDelta(part.ID, part.Delta)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeReasoningEnd:
			if active := activeReasoningContent[part.ID]; active != nil {
				if !part.ProviderMetadata.IsZero() {
					active.options = part.ProviderMetadata
				}
				content := ReasoningContent{
					Text:             active.text.String(),
					ProviderMetadata: active.options,
				}
				stepContent = append(stepContent, content)
				if opts.OnReasoningEnd != nil {
					attempt.published = true
					err := opts.OnReasoningEnd(part.ID, content)
					if err != nil {
						return err
					}
				}
				delete(activeReasoningContent, part.ID)
			}

		case StreamPartTypeToolInputStart:
			if opts.OnToolInputStart != nil {
				attempt.published = true
				err := opts.OnToolInputStart(part.ID, part.ToolCallName)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeToolInputDelta:
			if opts.OnToolInputDelta != nil {
				attempt.published = true
				err := opts.OnToolInputDelta(part.ID, part.Delta)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeToolInputEnd:
			if opts.OnToolInputEnd != nil {
				attempt.published = true
				err := opts.OnToolInputEnd(part.ID)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeToolCall:
			toolCall := ToolCallContent{
				ToolCallID:       part.ID,
				ToolName:         part.ToolCallName,
				Input:            part.ToolCallInput,
				ProviderExecuted: part.ProviderExecuted,
				ProviderMetadata: part.ProviderMetadata,
			}

			// Buffer the call. Validation, repair, and the OnToolCall
			// callback all wait until the stream has ended and the finish
			// reason is known: a provider that emits a ToolCall before a
			// length/error finish must not have its possibly-truncated
			// arguments repaired (repair may be an extra model call) or
			// exposed to consumers — provider-executed calls included; the
			// provider may run them, but consumers hear about them only for
			// completed turns (CHARM-2020).
			attempt.rawToolCalls = append(attempt.rawToolCalls, rawToolCall{contentIndex: len(stepContent), toolCall: toolCall})

		case StreamPartTypeToolResult:
			// Provider-executed tool results (e.g. web search)
			// are emitted by the provider and added directly
			// to the step content for multi-turn round-tripping.
			if part.ProviderExecuted {
				resultContent := ToolResultContent{
					ToolCallID:       part.ID,
					ToolName:         part.ToolCallName,
					ProviderExecuted: true,
					ProviderMetadata: part.ProviderMetadata,
				}
				stepContent = append(stepContent, resultContent)
				if opts.OnToolResult != nil {
					err := opts.OnToolResult(resultContent)
					if err != nil {
						return err
					}
				}
			}

		case StreamPartTypeSource:
			sourceContent := SourceContent{
				SourceType:       part.SourceType,
				ID:               part.ID,
				URL:              part.URL,
				Title:            part.Title,
				ProviderMetadata: part.ProviderMetadata,
			}
			stepContent = append(stepContent, sourceContent)
			if opts.OnSource != nil {
				attempt.published = true
				err := opts.OnSource(sourceContent)
				if err != nil {
					return err
				}
			}

		case modelapi.StreamPartTypeContent:
			if part.Content != nil {
				if tool, ok := modelapi.AsContentType[ToolCallContent](part.Content); ok && tool.ProviderExecuted {
					attempt.committed = true
					attempt.providerTool = true
				}
				if tool, ok := modelapi.AsContentType[ToolResultContent](part.Content); ok && tool.ProviderExecuted {
					attempt.committed = true
					attempt.providerTool = true
				}
				stepContent = append(stepContent, part.Content)
			}
		case StreamPartTypeFinish:
			seenFinish = true
			stepUsage = part.Usage
			stepFinishReason = part.FinishReason
			stepProviderMetadata = part.ProviderMetadata
			if opts.BeforeFinish == nil && opts.OnStreamFinish != nil {
				err := opts.OnStreamFinish(part.Usage, part.FinishReason, part.ProviderMetadata)
				if err != nil {
					return err
				}
			}

		case StreamPartTypeError:
			if part.Error == nil {
				return errors.New("model returned an empty stream error")
			}
			return attempt.interrupted(opts, part.Error)
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if !seenFinish {
		return attempt.interrupted(opts, modelapi.NewIncompleteStreamError())
	}
	attempt.response = Response{
		Content:          stepContent,
		FinishReason:     stepFinishReason,
		Usage:            stepUsage,
		Warnings:         stepWarnings,
		ProviderMetadata: stepProviderMetadata,
	}
	return nil
}

func (a *agent) completeStep(ctx context.Context, attempt *streamAttempt, opts AgentStreamCall, stepTools []AgentTool, stepInputMessages []Message, system string) (stepExecutionResult, error) {
	stepContent := attempt.response.Content
	stepFinishReason := attempt.response.FinishReason
	var stepToolCalls []ToolCallContent

	// Set up concurrent tool execution
	type toolExecutionRequest struct {
		toolCall ToolCallContent
		parallel bool
	}
	var pendingDispatches []toolExecutionRequest
	// Create a map for quick tool lookup
	toolMap := make(map[string]AgentTool)
	for _, tool := range stepTools {
		toolMap[tool.Info().Name] = tool
	}

	// Process buffered tool calls now that the finish reason is known.
	// Abnormal finishes — length, content filter, provider error, unknown —
	// can accompany incomplete arguments. Do not retain, repair, announce
	// or dispatch those calls (CHARM-2020).
	if stepFinishReason != FinishReasonStop && stepFinishReason != FinishReasonToolCalls {
		stepContent = slices.DeleteFunc(stepContent, func(item Content) bool {
			call, ok := modelapi.AsContentType[ToolCallContent](item)
			return ok && !call.ProviderExecuted
		})
	}
	// Splice each processed call into the position it was emitted at in the
	// stream, so step content preserves the provider's ordering. Calls
	// emitted back-to-back share the same recorded index; track insertions
	// so they land in emission order, not reversed.
	insertContent := func(at int, c Content) {
		stepContent = append(stepContent, nil)
		copy(stepContent[at+1:], stepContent[at:])
		stepContent[at] = c
	}
	inserted := 0
	for _, raw := range attempt.rawToolCalls {
		at := raw.contentIndex + inserted
		toolCall := raw.toolCall
		if toolCall.ToolName == "codemode" && !json.Valid([]byte(toolCall.Input)) {
			toolCall.Input = string(scriptJSON(map[string]string{"code": toolCall.Input}))
		}
		// Provider-executed tool calls (e.g. web search) were already run by
		// the provider. Keep their data for continuation.
		if toolCall.ProviderExecuted && (stepFinishReason == FinishReasonStop || stepFinishReason == FinishReasonToolCalls) {
			insertContent(at, toolCall)
			inserted++
			continue
		}
		if stepFinishReason != FinishReasonToolCalls {
			continue
		}
		// Validate and potentially repair the tool call
		validatedToolCall := a.validateAndRepairToolCall(ctx, toolCall, stepTools, system, stepInputMessages, opts.RepairToolCall)
		if validatedToolCall.ToolName == "codemode" {
			if opts.CodeMode.resume != nil {
				validatedToolCall.ScriptID = opts.CodeMode.resume.ID
			} else {
				validatedToolCall.ScriptID = id.New("script")
			}
		}
		stepToolCalls = append(stepToolCalls, validatedToolCall)
		insertContent(at, validatedToolCall)
		inserted++

		// Determine if tool can run in parallel
		isParallel := false
		if tool, exists := toolMap[validatedToolCall.ToolName]; exists {
			isParallel = tool.Info().Parallel && tool.Info().Effect == modelapi.EffectRead
		}

		// Buffer dispatch until stream is fully consumed so that all
		// OnToolCall callbacks complete before any tool result is written.
		pendingDispatches = append(pendingDispatches, toolExecutionRequest{toolCall: validatedToolCall, parallel: isParallel})
	}

	var toolResults []ToolResultContent
	seen := map[string]bool{}
	for _, req := range pendingDispatches {
		key := req.toolCall.ToolCallID
		if key == "" || seen[key] {
			return stepExecutionResult{}, errors.New("missing or duplicate tool call ID")
		}
		seen[key] = true
	}
	if attempt.feedback != "" || attempt.replacement != "" {
		stepContent = slices.DeleteFunc(stepContent, func(item Content) bool {
			_, text := modelapi.AsContentType[TextContent](item)
			_, thought := modelapi.AsContentType[ReasoningContent](item)
			return text || thought
		})
		if attempt.feedback != "" {
			attempt.response.FinishReason = modelapi.FinishReasonOther
		} else {
			stepContent = append(stepContent, TextContent{Text: attempt.replacement})
		}
	}
	messages := func() []Message {
		out := toResponseMessages(stepContent)
		if attempt.feedback != "" {
			msg := modelapi.NewUserMessage(attempt.feedback)
			msg.Metadata = &modelapi.MessageMetadata{Kind: "context"}
			out = append(out, msg)
		}
		return out
	}
	if opts.OnModelMessages != nil {
		if err := opts.OnModelMessages(messages()); err != nil {
			return stepExecutionResult{}, err
		}
	}
	if opts.OnToolCall != nil {
		for _, content := range stepContent {
			if item, ok := modelapi.AsContentType[ToolCallContent](content); ok {
				if err := opts.OnToolCall(item); err != nil {
					return stepExecutionResult{}, err
				}
			}
		}
	}
	if stepFinishReason == FinishReasonToolCalls {
		limits := ToolLimitsFrom(ctx).forBatch(len(pendingDispatches))
		ctx = WithToolLimits(ctx, limits)
		for i := 0; i < len(pendingDispatches); {
			if err := ctx.Err(); err != nil {
				return stepExecutionResult{}, err
			}
			end := i + 1
			if pendingDispatches[i].parallel {
				for end < len(pendingDispatches) && end-i < limits.Parallel && pendingDispatches[end].parallel {
					end++
				}
			}
			results := make([]ToolResultContent, end-i)
			var group sync.WaitGroup
			for index, req := range pendingDispatches[i:end] {
				run := func() {
					callCtx := opts.outputContext(ctx, req.toolCall.ToolCallID)
					if req.toolCall.ScriptID != "" {
						callCtx = context.WithValue(callCtx, scriptInvocation{}, req.toolCall.ScriptID)
					}
					results[index] = a.dispatchTool(callCtx, toolMap, req.toolCall, opts.AuthorizeTool, nil)
				}
				if end-i == 1 {
					run()
				} else {
					group.Go(run)
				}
			}
			group.Wait()
			for _, result := range results {
				if opts.OnToolResult != nil {
					if err := opts.OnToolResult(result); err != nil {
						return stepExecutionResult{}, err
					}
				}
				if opts.CodeMode.failure != nil {
					return stepExecutionResult{}, opts.CodeMode.failure
				}
				stepContent = append(stepContent, result)
				toolResults = append(toolResults, result)
			}
			i = end
		}
	}
	if err := ctx.Err(); err != nil {
		return stepExecutionResult{}, err
	}

	attempt.response.Content = stepContent
	stepResult := StepResult{
		Response: attempt.response,
		Messages: messages(),
	}

	// Determine if we should continue (has tool calls and not stopped)
	shouldContinue := len(stepToolCalls) > 0 && stepFinishReason == FinishReasonToolCalls && !hasStopTurn(toolResults)

	return stepExecutionResult{
		StepResult:     stepResult,
		ShouldContinue: shouldContinue || attempt.feedback != "",
	}, nil
}

func addUsage(a, b Usage) Usage {
	return Usage{
		InputTokens:       a.InputTokens + b.InputTokens,
		OutputTokens:      a.OutputTokens + b.OutputTokens,
		TotalTokens:       a.TotalTokens + b.TotalTokens,
		ReasoningTokens:   a.ReasoningTokens + b.ReasoningTokens,
		CacheReadTokens:   a.CacheReadTokens + b.CacheReadTokens,
		CacheReadReported: (a.CacheReadReported || a.CacheReadTokens > 0 || a == (Usage{})) && (b.CacheReadReported || b.CacheReadTokens > 0),
	}
}

// WithHeaders sets the headers for the agent.
func WithHeaders(headers map[string]string) AgentOption {
	return func(s *agentSettings) {
		s.headers = headers
	}
}

// WithUserAgent sets the User-Agent header for the agent. This overrides any
// provider-level User-Agent setting.
func WithUserAgent(ua string) AgentOption {
	return func(s *agentSettings) {
		s.userAgent = ua
	}
}

// WithProviderOptions sets the provider options for the agent.
func WithProviderOptions(providerOptions ProviderOptions) AgentOption {
	return func(s *agentSettings) {
		s.providerOptions = providerOptions
	}
}
