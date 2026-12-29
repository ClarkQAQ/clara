package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"clara/pkg/codemode"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	gjs "github.com/google/jsonschema-go/jsonschema"
	"github.com/kaptinlin/jsonschema"
)

type subagentSpec struct {
	provider string
	tools    []string
	reply    *subagentReply
	once     bool
}

type subagentReply struct {
	schema    json.RawMessage
	validator *gjs.Resolved
	value     json.RawMessage
}

func newSubagentReply(schema map[string]any) (*subagentReply, error) {
	if schema == nil {
		return nil, nil
	}
	if schema["type"] != "object" {
		return nil, errors.New("schema must be a JSON Schema with type object")
	}
	body, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	// Use the bundled meta-schema for preflight without a network fetch.
	// Resolve the original dialect for final answer validation.
	preflight := jsonschema.NewCompiler().SetDefaultDialect(jsonschema.Draft7)
	clear(preflight.Loaders)
	schema = maps.Clone(schema)
	delete(schema, "$schema")
	local, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	validation, err := preflight.ValidateSchema(local)
	if err != nil {
		return nil, fmt.Errorf("invalid reply schema: %w", err)
	}
	if !validation.IsValid() {
		return nil, fmt.Errorf("invalid reply schema: %v", validation.DetailedErrors())
	}
	var shape gjs.Schema
	if err := json.Unmarshal(body, &shape); err != nil {
		return nil, err
	}
	validator, err := shape.Resolve(nil)
	if err != nil {
		return nil, fmt.Errorf("invalid reply schema: %w", err)
	}
	return &subagentReply{schema: body, validator: validator}, nil
}

func (r *subagentReply) require(review core.FinishReview) core.FinishReview {
	asked := false
	return func(ctx context.Context, history []model.Message, text string) (core.FinishDecision, error) {
		if review != nil {
			decision, err := review(ctx, history, text)
			if err != nil || decision.Feedback != "" {
				return decision, err
			}
		}
		var result any
		err := json.Unmarshal([]byte(text), &result)
		if err == nil {
			err = r.validator.Validate(result)
		}
		if err == nil {
			r.value = json.RawMessage(text)
			return core.FinishDecision{}, nil
		}
		if asked {
			return core.FinishDecision{}, fmt.Errorf("subagent finished without a valid reply: %w", err)
		}
		asked = true
		return core.FinishDecision{Feedback: fmt.Sprintf("Return only a JSON object matching %s. Correct the following error: %v", r.schema, err)}, nil
	}
}

type subagentWait struct {
	call  string
	done  chan struct{}
	value json.RawMessage
	err   error
}

type subagentWaitKey struct{}
type subagentSenderKey struct{}

func withSubagentWait(ctx context.Context, wait bool) (context.Context, *subagentWait) {
	if !wait {
		return ctx, nil
	}
	id, _ := ctx.Value(subagentCallKey{}).(string)
	w := &subagentWait{call: id, done: make(chan struct{})}
	return context.WithValue(ctx, subagentWaitKey{}, w), w
}

func (w *subagentWait) await(ctx context.Context, target string) (tool.Result, error) {
	select {
	case <-ctx.Done():
		if waitExpired(ctx, ctx.Err()) {
			return pendingTask(target, core.ToolLimitsFrom(ctx).TaskWait)
		}
		return tool.Result{}, ctx.Err()
	case <-w.done:
		if w.err != nil {
			return tool.Result{}, w.err
		}
		return subagentResult(w.value)
	}
}

func (s *Scope) registerWait(ctx context.Context, entry *taskEntry, info Info) error {
	w, _ := ctx.Value(subagentWaitKey{}).(*subagentWait)
	if w == nil {
		if entry.spec.script != nil {
			to, _ := ctx.Value(subagentSenderKey{}).(*Scope)
			if to == nil {
				to = s
			}
			s.manager.mu.Lock()
			if entry.reports == nil {
				entry.reports = make(map[*Scope]bool)
			}
			entry.reports[to] = true
			s.manager.mu.Unlock()
		}
		return nil
	}
	entry.waiters = append(entry.waiters, w)
	return s.recordSubagentCall(ctx, info, w.call, nil)
}

func (s *Scope) finishWaits(entry *taskEntry, info Info, text string) error {
	if len(entry.waiters) == 0 {
		return nil
	}
	response := map[string]any{"text": text}
	switch {
	case info.Error != "":
		response = map[string]any{"error": info.Error}
	case info.Structured != nil:
		response = map[string]any{"result": info.Structured}
	}
	raw, err := json.Marshal(response)
	for _, w := range entry.waiters {
		w.value = raw
		w.err = s.recordSubagentCall(context.WithoutCancel(s.lifetime), info, w.call, raw)
		err = errors.Join(err, w.err)
	}
	return err
}

func (s *Scope) subagentAck(ctx context.Context, info Info, ack any) (tool.Result, error) {
	result, err := subagentResult(ack)
	if err != nil {
		return tool.Result{}, err
	}
	id, _ := ctx.Value(subagentCallKey{}).(string)
	return result, s.recordSubagentCall(ctx, info, id, json.RawMessage(result.Content))
}

// A receipt lives in the existing task history. A missing outcome marks a
// delivered request whose worker stopped before it recorded the answer.
func (s *Scope) recordSubagentCall(ctx context.Context, info Info, id string, value json.RawMessage) error {
	if s.options.Event == nil || id == "" {
		return nil
	}
	return s.options.Event(ctx, Event{Kind: "subagent.receipt", ID: info.ID, Name: info.Name, Path: info.Path, Role: info.Role, At: time.Now().UnixMilli(), ScriptID: id, Outcome: value})
}

// SubagentRecovery reconciles a pending Code Mode call without resending it.
// The host looks up the latest matching task record in this conversation.
func SubagentRecovery(lookup func(context.Context, string) (Event, error)) func(context.Context, model.ToolCall) (any, error) {
	return func(ctx context.Context, call model.ToolCall) (any, error) {
		if call.Name != subagentPrefix+"spawn" && call.Name != subagentPrefix+"send" || call.ID == "" {
			return nil, codemode.ErrUncertain
		}
		key := core.ScriptRequestID(ctx, call.ID)
		record, err := lookup(ctx, key)
		if err != nil || record.ScriptID != key || record.Kind != "subagent.receipt" || record.ID == "" {
			return nil, errors.Join(codemode.ErrUncertain, err)
		}
		if record.Outcome == nil {
			return map[string]string{"error": "The worker restarted before the subagent returned a result."}, nil
		}
		return record.Outcome, nil
	}
}

// SubagentRecordPrefix identifies the leading field of a task receipt without
// loading the task's transcript or depending on database-specific JSON queries.
func SubagentRecordPrefix(id string) string {
	b, _ := json.Marshal(id)
	return `{"script_id":` + string(b) + ","
}
