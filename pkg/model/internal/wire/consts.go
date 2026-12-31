package openai

// ReasoningEffortHigh requests high reasoning effort.
const ReasoningEffortHigh ReasoningEffort = "high"

// EasyInputMessageRole is the author role of a Responses API message item.
const (
	EasyInputMessageRoleUser      EasyInputMessageRole = "user"
	EasyInputMessageRoleAssistant EasyInputMessageRole = "assistant"
	EasyInputMessageRoleSystem    EasyInputMessageRole = "system"
	EasyInputMessageRoleDeveloper EasyInputMessageRole = "developer"
)

// ToolChoiceOptions selects how the model may call tools.
const (
	ToolChoiceOptionsNone     ToolChoiceOptions = "none"
	ToolChoiceOptionsAuto     ToolChoiceOptions = "auto"
	ToolChoiceOptionsRequired ToolChoiceOptions = "required"
)

// WebSearchToolTypeWebSearch marks the hosted web search tool.
const WebSearchToolTypeWebSearch WebSearchToolType = "web_search"

// ResponseNewParamsTruncationAuto enables automatic truncation.
const ResponseNewParamsTruncationAuto ResponseNewParamsTruncation = "auto"
