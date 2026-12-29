// Package tool provides optional, host-assembled Clara Core tools.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"github.com/google/jsonschema-go/jsonschema"
)

type Tool = core.AgentTool
type Result = core.ToolResponse
type Effect = model.Effect

const (
	EffectRead               = model.EffectRead
	EffectWrite              = model.EffectWrite
	EffectDelete             = model.EffectDelete
	EffectExecute            = model.EffectExecute
	EffectNetwork            = model.EffectNetwork
	EffectInteraction        = model.EffectInteraction
	EffectState              = model.EffectState
	EffectOther       Effect = "other"
	EffectAudio       Effect = "audio"
)

type Definition struct {
	Name, Description string
	InputSchema       json.RawMessage
	OutputSchema      json.RawMessage
	Effects           []Effect
	ParallelSafe      bool
	Timeout           time.Duration
	TaskWait          bool
	OutputLimit       int
}

// ManagedTimeout lets a routed handler set the deadline after choosing a channel.
// The catalog timeout is descriptive and may be stale by the time a call runs.
func ManagedTimeout(item Tool) Tool { return &managedTimeout{item} }

type managedTimeout struct{ Tool }

func (t managedTimeout) Info() model.ToolInfo {
	info := t.Tool.Info()
	info.ManagesTimeout = true
	return info
}

type timedTool struct {
	Tool
	timeout time.Duration
}

// WithTimeout sets the execution deadline used by the Agent. Zero inherits the tool's timeout.
func WithTimeout(item Tool, timeout time.Duration) Tool {
	if timeout <= 0 || item == nil {
		return item
	}
	return timedTool{Tool: item, timeout: timeout}
}

func (t timedTool) Info() model.ToolInfo {
	info := t.Tool.Info()
	info.Timeout = t.timeout
	return info
}

type runOverride struct {
	Tool
	run func(context.Context, model.ToolCall) (Result, error)
}

// WithRun keeps the tool's declaration and replaces its invocation handler.
func WithRun(item Tool, run func(context.Context, model.ToolCall) (Result, error)) Tool {
	return runOverride{Tool: item, run: run}
}

func (t runOverride) Run(ctx context.Context, call model.ToolCall) (Result, error) {
	return t.run(ctx, call)
}

type optionalTool struct {
	base      Tool
	info      model.ToolInfo
	run       func(context.Context, model.ToolCall) (Result, error)
	validator *jsonschema.Resolved
	schemaErr error
	limit     int
}

// Func validates arguments against the explicit input schema or the typed handler.
func Func[Input any](def Definition, handler func(context.Context, Input) (Result, error)) Tool {
	return FuncWithCall(def, func(ctx context.Context, input Input, _ model.ToolCall) (Result, error) {
		return handler(ctx, input)
	})
}

// FuncWithCall also passes invocation metadata to the validated handler.
func FuncWithCall[Input any](def Definition, handler func(context.Context, Input, model.ToolCall) (Result, error)) Tool {
	base := model.NewAgentTool(def.Name, def.Description, handler)
	info := base.Info()
	info.OutputSchema = def.OutputSchema
	info.Parallel, info.Timeout, info.TaskWait = def.ParallelSafe, def.Timeout, def.TaskWait
	for _, effect := range def.Effects {
		if info.Effect == "" || info.Effect == EffectNetwork {
			info.Effect = effect
		}
		if effect == EffectWrite || effect == EffectDelete || effect == EffectExecute {
			info.Effect = effect
			break
		}
	}
	if len(def.InputSchema) == 0 {
		input := info.InputSchema
		if input == nil {
			input = map[string]any{"type": "object", "properties": info.Parameters, "required": info.Required, "additionalProperties": false}
		}
		def.InputSchema, _ = json.Marshal(input)
	}
	var schema jsonschema.Schema
	var validator *jsonschema.Resolved
	err := json.Unmarshal(def.InputSchema, &schema)
	if err == nil {
		validator, err = schema.Resolve(nil)
		if err == nil {
			var fields struct {
				Properties map[string]any
				Required   []string
			}
			err = json.Unmarshal(def.InputSchema, &fields)
			info.Parameters, info.Required = fields.Properties, fields.Required
			if err == nil {
				info.InputSchema = nil
				err = json.Unmarshal(def.InputSchema, &info.InputSchema)
			}
		}
	}
	run := func(ctx context.Context, call model.ToolCall) (Result, error) {
		var input Input
		if err := json.Unmarshal([]byte(call.Input), &input); err != nil {
			return invalidInput(info, err), nil
		}
		return handler(ctx, input, call)
	}
	return &optionalTool{base: base, info: info, run: run, validator: validator, schemaErr: err, limit: def.OutputLimit}
}

func (tool *optionalTool) Info() model.ToolInfo { return tool.info }
func (tool *optionalTool) ProviderOptions() model.ProviderOptions {
	return tool.base.ProviderOptions()
}
func (tool *optionalTool) SetProviderOptions(options model.ProviderOptions) {
	tool.base.SetProviderOptions(options)
}
func (tool *optionalTool) SetParallel(value bool) { tool.info.Parallel = value }

func (tool *optionalTool) validateInput(input string) error {
	if tool.schemaErr != nil {
		return tool.schemaErr
	}
	var data any
	if err := json.Unmarshal([]byte(input), &data); err != nil {
		return err
	}
	return tool.validator.Validate(data)
}
func (tool *optionalTool) Run(ctx context.Context, call model.ToolCall) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if tool.schemaErr != nil {
		return Result{}, tool.schemaErr
	}
	if call.Input == "" {
		call.Input = "{}"
	}
	if err := tool.validateInput(call.Input); err != nil {
		return invalidInput(tool.info, err), nil
	}
	result, err := tool.run(ctx, call)
	limit := tool.limit
	if limit > 0 && result.MediaExceeds(limit) {
		return ErrorResult("Tool media exceeds its size limit."), err
	}
	if limit > 0 && len(result.Content) > limit && !result.Paged && core.ToolLimitsFrom(ctx).Store == nil {
		return ErrorResult(fmt.Sprintf("The tool ran but its %d-byte output exceeded %d bytes and the host has no output store.", len(result.Content), limit)), err
	}
	if err == nil && !result.Paged && core.ToolLimitsFrom(ctx).Store != nil {
		result = core.PageToolResult(ctx, result)
	}
	return result, err
}

// JSONResult encodes a value as JSON text without changing the script result type.
func JSONResult(value any) (Result, error) {
	body, err := json.Marshal(value)
	return TextResult(string(body)), err
}

func TextResult(text string) Result  { return model.NewTextResponse(text) }
func ErrorResult(text string) Result { return model.NewTextErrorResponse(text) }
func MediaResult(text string, data []byte, mime string) Result {
	result := model.NewMediaResponse(data, mime)
	result.Content = text
	return result
}

func invalidInput(info model.ToolInfo, err error) Result {
	names := make([]string, 0, len(info.Parameters))
	for name := range info.Parameters {
		names = append(names, name)
	}
	slices.Sort(names)
	message := fmt.Sprintf("%s: invalid arguments: %v", info.Name, err)
	if info.InputSchema["additionalProperties"] == false {
		if len(names) == 0 {
			message += "\nPass an empty object {}."
		} else {
			message += "\nAllowed fields: " + strings.Join(names, ", ") + "."
		}
	}
	if len(info.Required) > 0 {
		message += " Required: " + strings.Join(info.Required, ", ") + "."
	}
	return ErrorResult(message + " Tool did not run.")
}

// ValidateInput checks calls before an adapter routes them to a different backend.
func ValidateInput(item Tool, input string) (Result, bool) {
	if v, ok := item.(*optionalTool); ok {
		if err := v.validateInput(input); err != nil {
			return invalidInput(v.info, err), false
		}
	}
	return Result{}, true
}
