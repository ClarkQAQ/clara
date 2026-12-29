package model

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// FinishReason represents why a language model finished generating a response.
//
// Can be one of the following:
// - `stop`: model generated stop sequence
// - `length`: model generated maximum number of tokens
// - `content-filter`: content filter violation stopped the model
// - `tool-calls`: model triggered tool calls
// - `error`: model stopped because of an error
// - `other`: model stopped for other reasons
// - `unknown`: the model has not transmitted a finish reason.
type FinishReason string

const (
	// FinishReasonStop indicates the model generated a stop sequence.
	FinishReasonStop FinishReason = "stop" // model generated stop sequence
	// FinishReasonLength indicates the model generated maximum number of tokens.
	FinishReasonLength FinishReason = "length" // model generated maximum number of tokens
	// FinishReasonContentFilter indicates content filter violation stopped the model.
	FinishReasonContentFilter FinishReason = "content-filter" // content filter violation stopped the model
	// FinishReasonToolCalls indicates the model triggered tool calls.
	FinishReasonToolCalls FinishReason = "tool-calls" // model triggered tool calls
	// FinishReasonError indicates the model stopped because of an error.
	FinishReasonError FinishReason = "error" // model stopped because of an error
	// FinishReasonOther indicates the model stopped for other reasons.
	FinishReasonOther FinishReason = "other" // model stopped for other reasons
	// FinishReasonUnknown indicates the model has not transmitted a finish reason.
	FinishReasonUnknown FinishReason = "unknown" // the model has not transmitted a finish reason
)

// Prompt represents a list of messages for the language model.
type Prompt []Message

// MessageRole represents the role of a message.
type MessageRole string

const (
	// MessageRoleSystem represents a system message.
	MessageRoleSystem MessageRole = "system"
	// MessageRoleDeveloper represents host policy below the system instructions.
	MessageRoleDeveloper MessageRole = "developer"
	// MessageRoleUser represents a user message.
	MessageRoleUser MessageRole = "user"
	// MessageRoleAssistant represents an assistant message.
	MessageRoleAssistant MessageRole = "assistant"
	// MessageRoleTool represents a tool message.
	MessageRoleTool MessageRole = "tool"
)

// Message represents a message in a prompt.
type Message struct {
	Role            MessageRole      `json:"role"`
	Content         []MessagePart    `json:"content"`
	ProviderOptions ProviderOptions  `json:"provider_options"`
	Metadata        *MessageMetadata `json:"metadata,omitempty"`
}

// MessageMetadata describes transcript boundaries without changing provider wire formats.
type MessageMetadata struct {
	SubmissionID   string            `json:"submission_id,omitempty"`
	SubmissionMode string            `json:"submission_mode,omitempty"`
	Subagents      map[string][]byte `json:"subagents,omitempty"`
	// ScriptState keeps the JS property order intact through storage codecs.
	ScriptState []byte `json:"script_state,omitempty"`
	// DispatchMessageID identifies the assignment boundary in a worker checkpoint.
	DispatchMessageID string `json:"dispatch_message_id,omitempty"`
	// TaskRevision tracks delivery inside a local child session only.
	TaskRevision int64 `json:"-"`
	// LoadedTools retains on-demand tool selections across a compaction handoff.
	LoadedTools []string `json:"loaded_tools,omitempty"`
	// Successful file operations survive later handoffs even when the request
	// has room only for a count of the affected files.
	ReadFiles     []string `json:"read_files,omitempty"`
	ModifiedFiles []string `json:"modified_files,omitempty"`
	QuestionID    string   `json:"question_id,omitempty"`
	Kind          string   `json:"kind,omitempty"`
	TurnID        string   `json:"turn_id,omitempty"`
	// PlanMode follows queued child-task input until delivery within the running session.
	PlanMode *bool `json:"-"`
}

// MessageKindInternalTurn identifies a turn started by the host.
const MessageKindInternalTurn = "internal_turn"

// AsContentType converts a Content interface to a specific content type.
func AsContentType[T Content](content Content) (T, bool) {
	var zero T
	if content == nil {
		return zero, false
	}
	switch v := any(content).(type) {
	case T:
		return v, true
	case *T:
		return *v, true
	default:
		return zero, false
	}
}

// AsMessagePart converts a MessagePart interface to a specific message part type.
func AsMessagePart[T MessagePart](content MessagePart) (T, bool) {
	var zero T
	if content == nil {
		return zero, false
	}
	switch v := any(content).(type) {
	case T:
		return v, true
	case *T:
		return *v, true
	default:
		return zero, false
	}
}

// MessagePart represents a part of a message content.
type MessagePart interface {
	GetType() ContentType
	Options() ProviderOptions
}

// TextPart represents text content in a message.
type TextPart struct {
	Phase           string          `json:"phase,omitempty"`
	Text            string          `json:"text"`
	ProviderOptions ProviderOptions `json:"provider_options"`
}

// GetType returns the type of the text part.
func (t TextPart) GetType() ContentType {
	return ContentTypeText
}

// Options returns the provider options for the text part.
func (t TextPart) Options() ProviderOptions {
	return t.ProviderOptions
}

// ReasoningPart represents reasoning content in a message.
type ReasoningPart struct {
	Text            string          `json:"text"`
	ItemID          string          `json:"item_id,omitempty"`
	Encrypted       *string         `json:"encrypted,omitempty"`
	ProviderOptions ProviderOptions `json:"provider_options"`
}

// GetType returns the type of the reasoning part.
func (r ReasoningPart) GetType() ContentType {
	return ContentTypeReasoning
}

// Options returns the provider options for the reasoning part.
func (r ReasoningPart) Options() ProviderOptions {
	return r.ProviderOptions
}

// FilePart represents file content in a message.
type FilePart struct {
	Filename        string          `json:"filename"`
	Data            []byte          `json:"data"`
	MediaType       string          `json:"media_type"`
	ProviderOptions ProviderOptions `json:"provider_options"`
}

// GetType returns the type of the file part.
func (f FilePart) GetType() ContentType {
	return ContentTypeFile
}

// Options returns the provider options for the file part.
func (f FilePart) Options() ProviderOptions {
	return f.ProviderOptions
}

// ToolCallPart represents a tool call in a message.
type ToolCallPart struct {
	ToolCallID       string          `json:"tool_call_id"`
	ToolName         string          `json:"tool_name"`
	Input            string          `json:"input"` // the json string
	ProviderExecuted bool            `json:"provider_executed"`
	ProviderOptions  ProviderOptions `json:"provider_options"`
}

// GetType returns the type of the tool call part.
func (t ToolCallPart) GetType() ContentType {
	return ContentTypeToolCall
}

// Options returns the provider options for the tool call part.
func (t ToolCallPart) Options() ProviderOptions {
	return t.ProviderOptions
}

// ToolResultPart represents a tool result in a message.
type ToolResultPart struct {
	ToolCallID       string                  `json:"tool_call_id"`
	Output           ToolResultOutputContent `json:"output"`
	ProviderExecuted bool                    `json:"provider_executed"`
	ProviderOptions  ProviderOptions         `json:"provider_options"`
	ClientMetadata   string                  `json:"client_metadata,omitempty"`
}

// GetType returns the type of the tool result part.
func (t ToolResultPart) GetType() ContentType {
	return ContentTypeToolResult
}

// Options returns the provider options for the tool result part.
func (t ToolResultPart) Options() ProviderOptions {
	return t.ProviderOptions
}

// ToolResultContentType represents the type of tool result output.
type ToolResultContentType string

const (
	// ToolResultContentTypeText represents text output.
	ToolResultContentTypeText ToolResultContentType = "text"
	// ToolResultContentTypeError represents error text output.
	ToolResultContentTypeError ToolResultContentType = "error"
	// ToolResultContentTypeMedia represents content output.
	ToolResultContentTypeMedia ToolResultContentType = "media"
)

// ToolResultOutputContent represents the output content of a tool result.
type ToolResultOutputContent interface {
	GetType() ToolResultContentType
}

// ToolResultOutputContentText represents text output content of a tool result.
type ToolResultOutputContentText struct {
	Text string `json:"text"`
}

// GetType returns the type of the tool result output content text.
func (t ToolResultOutputContentText) GetType() ToolResultContentType {
	return ToolResultContentTypeText
}

// ToolResultOutputContentError represents error output content of a tool result.
type ToolResultOutputContentError struct {
	Error error `json:"error"`
}

// GetType returns the type of the tool result output content error.
func (t ToolResultOutputContentError) GetType() ToolResultContentType {
	return ToolResultContentTypeError
}

// ToolImage holds a base64-encoded media part of a tool result.
type ToolImage struct {
	Data      string `json:"data"`
	MediaType string `json:"media_type"`
}

// ToolResultOutputContentMedia keeps the first item inline for single-media results.
type ToolResultOutputContentMedia struct {
	Data             string      `json:"data"`           // for media type (base64)
	MediaType        string      `json:"media_type"`     // for media type
	Text             string      `json:"text,omitempty"` // optional text content accompanying the media
	AdditionalImages []ToolImage `json:"additional_images,omitempty"`
	// ImageOffsets records each image's byte position in Text, primary first.
	ImageOffsets []int `json:"image_offsets,omitempty"`
}

// Parts returns the primary media and any additional images in output order.
func (t ToolResultOutputContentMedia) Parts() []ToolImage {
	parts := make([]ToolImage, 1, 1+len(t.AdditionalImages))
	parts[0] = ToolImage{Data: t.Data, MediaType: t.MediaType}
	return append(parts, t.AdditionalImages...)
}

// TextSegments returns the text before, between and after the media parts.
func (t ToolResultOutputContentMedia) TextSegments() []string {
	return SplitImageText(t.Text, t.ImageOffsets, 1+len(t.AdditionalImages))
}

// TextWithPlaceholder preserves image positions when a projection omits pixels.
func (t ToolResultOutputContentMedia) TextWithPlaceholder(placeholder string) string {
	if len(t.ImageOffsets) == 0 {
		return placeholder + " " + t.Text
	}
	return strings.Join(t.TextSegments(), "\n"+placeholder+"\n")
}

// SplitImageText splits text at UTF-8 byte offsets. Missing or invalid positions
// keep the full text before all images, as in histories saved without offsets.
func SplitImageText(text string, offsets []int, count int) []string {
	segments := make([]string, count+1)
	segments[0] = text
	if len(offsets) != count {
		return segments
	}
	prev := 0
	for _, offset := range offsets {
		if offset < prev || offset > len(text) || offset < len(text) && !utf8.RuneStart(text[offset]) {
			return segments
		}
		prev = offset
	}
	start := 0
	for i, offset := range offsets {
		segments[i] = text[start:offset]
		start = offset
	}
	segments[count] = text[start:]
	return segments
}

// GetType returns the type of the tool result output content media.
func (t ToolResultOutputContentMedia) GetType() ToolResultContentType {
	return ToolResultContentTypeMedia
}

// AsToolResultOutputType converts a ToolResultOutputContent interface to a specific type.
func AsToolResultOutputType[T ToolResultOutputContent](content ToolResultOutputContent) (T, bool) {
	var zero T
	if content == nil {
		return zero, false
	}
	switch v := any(content).(type) {
	case T:
		return v, true
	case *T:
		return *v, true
	default:
		return zero, false
	}
}

// ContentType represents the type of content.
type ContentType string

const (
	// ContentTypeText represents text content.
	ContentTypeText ContentType = "text"
	// ContentTypeReasoning represents reasoning content.
	ContentTypeReasoning ContentType = "reasoning"
	// ContentTypeFile represents file content.
	ContentTypeFile ContentType = "file"
	// ContentTypeSource represents source content.
	ContentTypeSource ContentType = "source"
	// ContentTypeToolCall represents a tool call.
	ContentTypeToolCall ContentType = "tool-call"
	// ContentTypeToolResult represents a tool result.
	ContentTypeToolResult ContentType = "tool-result"
)

// Content represents generated content from the model.
type Content interface {
	GetType() ContentType
}

// TextContent represents text that the model has generated.
type TextContent struct {
	// The text content.
	Text             string           `json:"text"`
	ProviderMetadata ProviderMetadata `json:"provider_metadata"`
}

// GetType returns the type of the text content.
func (t TextContent) GetType() ContentType {
	return ContentTypeText
}

// ReasoningContent represents reasoning that the model has generated.
type ReasoningContent struct {
	Text             string           `json:"text"`
	ProviderMetadata ProviderMetadata `json:"provider_metadata"`
}

// GetType returns the type of the reasoning content.
func (r ReasoningContent) GetType() ContentType {
	return ContentTypeReasoning
}

// FileContent represents a file that has been generated by the model.
// Generated files as base64 encoded strings or binary data.
// The files should be returned without any unnecessary conversion.
type FileContent struct {
	// The IANA media type of the file, e.g. `image/png` or `audio/mp3`.
	// @see https://www.iana.org/assignments/media-types/media-types.xhtml
	MediaType string `json:"media_type"`
	// Generated file data as binary data.
	Data             []byte           `json:"data"`
	ProviderMetadata ProviderMetadata `json:"provider_metadata"`
}

// GetType returns the type of the file content.
func (f FileContent) GetType() ContentType {
	return ContentTypeFile
}

// SourceType represents the type of source.
type SourceType string

const (
	// SourceTypeURL represents a URL source.
	SourceTypeURL SourceType = "url"
	// SourceTypeDocument represents a document source.
	SourceTypeDocument SourceType = "document"
)

// SourceContent represents a source that has been used as input to generate the response.
type SourceContent struct {
	SourceType       SourceType       `json:"source_type"` // "url" or "document"
	ID               string           `json:"id"`
	URL              string           `json:"url"` // for URL sources
	Title            string           `json:"title"`
	MediaType        string           `json:"media_type"` // for document sources (IANA media type)
	Filename         string           `json:"filename"`   // for document sources
	ProviderMetadata ProviderMetadata `json:"provider_metadata"`
}

// GetType returns the type of the source content.
func (s SourceContent) GetType() ContentType {
	return ContentTypeSource
}

// ToolCallContent represents tool calls that the model has generated.
type ToolCallContent struct {
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name"`
	// ParentToolCallID identifies a nested call's current script invocation.
	ParentToolCallID string `json:"parent_tool_call_id,omitempty"`
	// ScriptID stays stable when a paused script resumes under a new call ID.
	ScriptID string `json:"script_id,omitempty"`
	// Stringified JSON object with the tool call arguments.
	// Must match the parameters schema of the tool.
	Input string `json:"input"`
	// Whether the tool call will be executed by the provider.
	// If this flag is not set or is false, the tool call will be executed by the client.
	ProviderExecuted bool `json:"provider_executed"`
	// Additional provider-specific metadata for the tool call.
	ProviderMetadata ProviderMetadata `json:"provider_metadata"`
	// Whether this tool call is invalid (failed validation/parsing)
	Invalid bool `json:"invalid,omitempty"`
	// Error that occurred during validation/parsing (only set if Invalid is true)
	ValidationError error `json:"validation_error,omitempty"`
}

// GetType returns the type of the tool call content.
func (t ToolCallContent) GetType() ContentType {
	return ContentTypeToolCall
}

// ToolResultContent represents result of a tool call that has been executed by the provider.
type ToolResultContent struct {
	// Available to host callbacks only, outside model history and events.
	OriginalOutput ToolOutputReference `json:"-"`
	// The ID of the tool call that this result is associated with.
	ToolCallID string `json:"tool_call_id"`
	// Name of the tool that generated this result.
	ToolName string `json:"tool_name"`
	// Result of the tool call. This is a JSON-serializable object.
	Result         ToolResultOutputContent `json:"result"`
	ClientMetadata string                  `json:"client_metadata"` // Metadata from the client that executed the tool
	// Whether the tool result was generated by the provider.
	// If this flag is set to true, the tool result was generated by the provider.
	// If this flag is not set or is false, the tool result was generated by the client.
	ProviderExecuted bool `json:"provider_executed"`
	// Additional provider-specific metadata for the tool result.
	ProviderMetadata ProviderMetadata `json:"provider_metadata"`
	// StopTurn indicates that the agent loop should stop after this result.
	// The tool result is still delivered to the model's context, but the model
	// does not get another chance to make tool calls in the same turn.
	StopTurn bool `json:"stop_turn,omitempty"`
}

// GetType returns the type of the tool result content.
func (t ToolResultContent) GetType() ContentType {
	return ContentTypeToolResult
}

// ToolType represents the type of tool.
type ToolType string

const (
	// ToolTypeFunction represents a function tool.
	ToolTypeFunction ToolType = "function"
	// ToolTypeProviderDefined represents a provider-defined tool.
	ToolTypeProviderDefined ToolType = "provider-defined"
)

// Tool represents a tool that can be used by the model.
//
// Note: this is **not** the user-facing tool definition. The AI SDK methods will
// map the user-facing tool definitions to this format.
type Tool interface {
	GetType() ToolType
	GetName() string
}

// FunctionTool represents a function tool.
//
// A tool has a name, a description, and a set of parameters.
type FunctionTool struct {
	// Name of the tool. Unique within this model call.
	Name string `json:"name"`
	// Description of the tool. The language model uses this to understand the
	// tool's purpose and to provide better completion suggestions.
	Description string `json:"description"`
	// InputSchema - the parameters that the tool expects. The language model uses this to
	// understand the tool's input requirements and to provide matching suggestions.
	InputSchema map[string]any `json:"input_schema"` // JSON Schema
	// OutputSchema describes the script value for SDK consumers. Providers receive only the input.
	OutputSchema json.RawMessage `json:"-"`
	// ProviderOptions are provider-specific options for the tool.
	ProviderOptions ProviderOptions `json:"provider_options"`
}

// GetType returns the type of the function tool.
func (f FunctionTool) GetType() ToolType {
	return ToolTypeFunction
}

// GetName returns the name of the function tool.
func (f FunctionTool) GetName() string {
	return f.Name
}

// ProviderDefinedTool represents the configuration of a tool that is defined by the provider.
type ProviderDefinedTool struct {
	// ID of the tool. Should follow the format `<provider-name>.<unique-tool-name>`.
	ID string `json:"id"`
	// Name of the tool that the user must use in the tool set.
	Name string `json:"name"`
	// Args for configuring the tool. Must match the expected arguments defined by the provider for this tool.
	Args map[string]any `json:"args"`
}

// GetType returns the type of the provider-defined tool.
func (p ProviderDefinedTool) GetType() ToolType {
	return ToolTypeProviderDefined
}

// GetName returns the name of the provider-defined tool.
func (p ProviderDefinedTool) GetName() string {
	return p.Name
}

// NewUserMessage creates a new user message with the given prompt and optional files.
func NewUserMessage(prompt string, files ...FilePart) Message {
	content := make([]MessagePart, 0, len(files)+1)
	content = append(content, TextPart{Text: prompt})

	for _, f := range files {
		content = append(content, f)
	}

	return Message{
		Role:    MessageRoleUser,
		Content: content,
	}
}

// NewSystemMessage creates a new system message with the given prompts.
func NewSystemMessage(prompt ...string) Message {
	content := make([]MessagePart, 0, len(prompt))
	for _, p := range prompt {
		content = append(content, TextPart{Text: p})
	}

	return Message{
		Role:    MessageRoleSystem,
		Content: content,
	}
}

// NewDeveloperMessage creates text-only host instructions.
func NewDeveloperMessage(text ...string) Message {
	message := NewSystemMessage(text...)
	message.Role = MessageRoleDeveloper
	return message
}
