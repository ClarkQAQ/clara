package model

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"clara/pkg/model/schema"
)

// Effect describes the effect of a tool invocation.
type Effect string

const (
	EffectRead        Effect = "read"
	EffectWrite       Effect = "write"
	EffectDelete      Effect = "delete"
	EffectExecute     Effect = "execute"
	EffectNetwork     Effect = "network"
	EffectInteraction Effect = "interaction"
	EffectState       Effect = "state"
)

// Schema represents a JSON schema for tool input validation.
type Schema = schema.Schema

// ToolInfo represents tool metadata, matching the existing pattern.
type ToolInfo struct {
	OutputSchema   json.RawMessage `json:"-"`
	Effect         Effect
	Timeout        time.Duration
	ManagesTimeout bool           `json:"-"`
	TaskWait       bool           `json:"-"`
	Name           string         `json:"name"`
	Description    string         `json:"description"`
	Parameters     map[string]any `json:"parameters"`
	InputSchema    map[string]any `json:"input_schema,omitempty"`
	Required       []string       `json:"required"`
	Parallel       bool           `json:"parallel"` // Whether this tool can run in parallel with other tools
}

// ToolCall represents a tool invocation, matching the existing pattern.
type ToolCall struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input string `json:"input"`
}

// ToolOutputReference identifies the original text before host paging.
type ToolOutputReference struct {
	Ref       string
	Bytes     int64
	SaveError string
}

// ToolResponse represents the response from a tool execution, matching the existing pattern.
type ToolResponse struct {
	// ScriptValue and ScriptDiagnostic separate the program value from model-facing output.
	ScriptValue      any    `json:"-"`
	ScriptDiagnostic string `json:"-"`
	Type             string `json:"type"`
	Content          string `json:"content"`
	// Data contains binary data for image/media responses (e.g., image bytes, audio data).
	Data             []byte     `json:"data,omitempty"`
	AdditionalImages []FilePart `json:"additional_images,omitempty"`
	// ImageOffsets records each image's byte position in Content, primary first.
	ImageOffsets []int `json:"image_offsets,omitempty"`
	// MediaType specifies the MIME type of the media (e.g., "image/png", "audio/wav").
	MediaType      string              `json:"media_type,omitempty"`
	Metadata       string              `json:"metadata,omitempty"`
	IsError        bool                `json:"is_error"`
	StopTurn       bool                `json:"stop_turn,omitempty"`
	Paged          bool                `json:"-"` // The handler already supplied a range and continuation.
	StatusBytes    int                 `json:"-"` // Leading execution status to retain if output persistence fails.
	OriginalOutput ToolOutputReference `json:"-"`
}

// MediaExceeds checks the host's existing per-item limit for every media part.
func (r ToolResponse) MediaExceeds(limit int) bool {
	if len(r.Data) > limit {
		return true
	}
	for _, part := range r.AdditionalImages {
		if len(part.Data) > limit {
			return true
		}
	}
	return false
}

// NewTextResponse creates a text response.
func NewTextResponse(content string) ToolResponse {
	return ToolResponse{
		Type:    "text",
		Content: content,
	}
}

// NewTextErrorResponse creates an error response.
func NewTextErrorResponse(content string) ToolResponse {
	return ToolResponse{
		Type:    "text",
		Content: content,
		IsError: true,
	}
}

// NewImageResponse creates an image response with binary data.
func NewImageResponse(data []byte, mediaType string) ToolResponse {
	return ToolResponse{
		Type:      "image",
		Data:      data,
		MediaType: mediaType,
	}
}

// NewMediaResponse creates a media response with binary data (e.g., audio, video).
func NewMediaResponse(data []byte, mediaType string) ToolResponse {
	return ToolResponse{
		Type:      "media",
		Data:      data,
		MediaType: mediaType,
	}
}

// WithResponseMetadata adds metadata to a response.
func WithResponseMetadata(response ToolResponse, metadata any) ToolResponse {
	if metadata != nil {
		metadataBytes, err := json.Marshal(metadata)
		if err != nil {
			return response
		}
		response.Metadata = string(metadataBytes)
	}
	return response
}

// AgentTool represents a tool that can be called by a language model.
// This matches the existing BaseTool interface pattern.
type AgentTool interface {
	Info() ToolInfo
	Run(ctx context.Context, params ToolCall) (ToolResponse, error)
	ProviderOptions() ProviderOptions
	SetProviderOptions(opts ProviderOptions)
}

// NewAgentTool creates a typed tool from a function with automatic schema generation.
// This is the recommended way to create tools.
func NewAgentTool[TInput any](
	name string,
	description string,
	fn func(ctx context.Context, input TInput, call ToolCall) (ToolResponse, error),
) AgentTool {
	schema := schema.Generate(reflect.TypeFor[TInput]())

	return &funcToolWrapper[TInput]{
		name:        name,
		description: description,
		fn:          fn,
		schema:      schema,
		parallel:    false, // Default to sequential execution
	}
}

// NewParallelAgentTool creates a typed tool from a function with automatic schema generation.
// This also marks a tool as safe to run in parallel with other tools.
func NewParallelAgentTool[TInput any](
	name string,
	description string,
	fn func(ctx context.Context, input TInput, call ToolCall) (ToolResponse, error),
) AgentTool {
	tool := NewAgentTool(name, description, fn)
	// Try to use the SetParallel method if available
	if setter, ok := tool.(interface{ SetParallel(bool) }); ok {
		setter.SetParallel(true)
	}
	return tool
}

// funcToolWrapper wraps a function to implement the AgentTool interface.
type funcToolWrapper[TInput any] struct {
	name            string
	description     string
	fn              func(ctx context.Context, input TInput, call ToolCall) (ToolResponse, error)
	schema          Schema
	providerOptions ProviderOptions
	parallel        bool
}

func (w *funcToolWrapper[TInput]) SetProviderOptions(opts ProviderOptions) {
	w.providerOptions = opts
}

func (w *funcToolWrapper[TInput]) ProviderOptions() ProviderOptions {
	return w.providerOptions
}

func (w *funcToolWrapper[TInput]) SetParallel(parallel bool) {
	w.parallel = parallel
}

func (w *funcToolWrapper[TInput]) Info() ToolInfo {
	required := w.schema.Required
	if required == nil {
		required = []string{}
	}
	var input map[string]any
	if w.schema.AdditionalProperties != nil {
		input = schema.ToMap(w.schema)
	}
	return ToolInfo{
		InputSchema: input,
		Name:        w.name,
		Description: w.description,
		Parameters:  schema.ToParameters(w.schema),
		Required:    required,
		Parallel:    w.parallel,
	}
}

func (w *funcToolWrapper[TInput]) Run(ctx context.Context, params ToolCall) (ToolResponse, error) {
	var input TInput
	if err := json.Unmarshal([]byte(params.Input), &input); err != nil {
		return NewTextErrorResponse(fmt.Sprintf("invalid parameters: %s", err)), nil
	}

	return w.fn(ctx, input, params)
}
