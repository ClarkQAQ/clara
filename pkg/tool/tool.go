// Package tool provides optional, host-assembled Clara Core tools.
package tool

import (
	"context"
	"encoding/json"
	"errors"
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

type optionalTool struct {
	base      Tool
	info      model.ToolInfo
	run       func(context.Context, model.ToolCall) (Result, error)
	validator *jsonschema.Resolved
	schemaErr error
	limit     int
}

// Func adapts a typed handler to a Yuzu-style AgentTool.
func Func[Input any](def Definition, handler func(context.Context, Input) (Result, error)) Tool {
	return funcWithCall(def, func(ctx context.Context, input Input, _ model.ToolCall) (Result, error) {
		return handler(ctx, input)
	})
}

func funcWithCall[Input any](def Definition, handler func(context.Context, Input, model.ToolCall) (Result, error)) Tool {
	run := func(ctx context.Context, call model.ToolCall) (Result, error) {
		var input Input
		if err := json.Unmarshal([]byte(call.Input), &input); err != nil {
			return ErrorResult(err.Error()), nil
		}
		return handler(ctx, input, call)
	}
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
		def.InputSchema, _ = json.Marshal(map[string]any{"type": "object", "properties": info.Parameters, "required": info.Required, "additionalProperties": false})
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
				err = json.Unmarshal(def.InputSchema, &info.InputSchema)
			}
		}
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

func (tool *optionalTool) Run(ctx context.Context, call model.ToolCall) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if tool.schemaErr != nil {
		return Result{}, tool.schemaErr
	}
	if len(call.Input) > 8<<20 {
		return Result{}, errors.New("tool input limit reached")
	}
	if call.Input == "" {
		call.Input = "{}"
	}
	var data any
	if err := json.Unmarshal([]byte(call.Input), &data); err != nil {
		return tool.invalidInput(err), nil
	}
	if err := tool.validator.Validate(data); err != nil {
		return tool.invalidInput(err), nil
	}
	result, err := tool.run(ctx, call)
	limit := tool.limit
	if limit <= 0 || limit > 16<<20 {
		limit = 16 << 20
	}
	if len(result.Data) > limit {
		return ErrorResult("Tool media exceeds its size limit."), err
	}
	if len(result.Content) > limit && !result.Paged && core.ToolLimitsFrom(ctx).Store == nil {
		return ErrorResult(fmt.Sprintf("The tool ran but its %d-byte output exceeded %d bytes and the host has no output store.", len(result.Content), limit)), err
	}
	if err == nil && !result.Paged && core.ToolLimitsFrom(ctx).Store != nil {
		result = core.PageToolResult(ctx, result)
	}
	return result, err
}

func TextResult(text string) Result  { return model.NewTextResponse(text) }
func ErrorResult(text string) Result { return model.NewTextErrorResponse(text) }
func MediaResult(text string, data []byte, mime string) Result {
	result := model.NewMediaResponse(data, mime)
	result.Content = text
	return result
}

func (tool *optionalTool) invalidInput(err error) Result {
	names := make([]string, 0, len(tool.info.Parameters))
	for name := range tool.info.Parameters {
		names = append(names, name)
	}
	slices.Sort(names)
	return ErrorResult(fmt.Sprintf("%s: invalid arguments: %v\nAllowed fields: %s. Required: %s. Use the tool schema; no arguments were executed", tool.info.Name, err, strings.Join(names, ", "), strings.Join(tool.info.Required, ", ")))
}
