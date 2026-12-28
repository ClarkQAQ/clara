package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"clara/pkg/codemode"
	"clara/pkg/core"
	"clara/pkg/model"
	"github.com/kaptinlin/jsonschema"
)

type subagentSpec struct {
	provider string
	tools    []string
	reply    *subagentReply
	once     bool
}

type subagentReply struct {
	tool  Tool
	mu    sync.Mutex
	value json.RawMessage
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
	// Func resolves and validates replies against the original dialect.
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
	reply := &subagentReply{}
	reply.tool = Func(Definition{Name: "reply", Description: "Submit the final structured result as the arguments to this tool. A valid reply ends this task.", Effects: []Effect{EffectInteraction}, InputSchema: body, OutputSchema: TextSchema()}, func(_ context.Context, in json.RawMessage) (Result, error) {
		reply.mu.Lock()
		defer reply.mu.Unlock()
		if reply.value != nil {
			return ErrorResult("A result was already submitted."), nil
		}
		reply.value = in
		result := TextResult("Result submitted.")
		result.StopTurn = true
		return result, nil
	})
	if err := reply.tool.(*optionalTool).schemaErr; err != nil {
		return nil, fmt.Errorf("invalid reply schema: %w", err)
	}
	return reply, nil
}

func requireSubagentReply(review core.FinishReview) core.FinishReview {
	asked := false
	return func(ctx context.Context, history []model.Message, text string) (core.FinishDecision, error) {
		if review != nil {
			decision, err := review(ctx, history, text)
			if err != nil || decision.Feedback != "" {
				return decision, err
			}
		}
		if asked {
			return core.FinishDecision{}, errors.New("subagent finished without a valid reply")
		}
		asked = true
		return core.FinishDecision{Feedback: "Call reply with the final result as its arguments, following its JSON schema."}, nil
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

func (w *subagentWait) await(ctx context.Context) (Result, error) {
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-w.done:
		if w.err != nil {
			return Result{}, w.err
		}
		return subagentResult(w.value)
	}
}

func (s *TaskScope) registerWait(ctx context.Context, entry *taskEntry, info TaskInfo) error {
	w, _ := ctx.Value(subagentWaitKey{}).(*subagentWait)
	if w == nil {
		if entry.spec.script != nil {
			to, _ := ctx.Value(subagentSenderKey{}).(*TaskScope)
			if to == nil {
				to = s
			}
			s.manager.mu.Lock()
			if entry.reports == nil {
				entry.reports = make(map[*TaskScope]bool)
			}
			entry.reports[to] = true
			s.manager.mu.Unlock()
		}
		return nil
	}
	entry.waiters = append(entry.waiters, w)
	return s.recordSubagentCall(ctx, info, w.call, nil)
}

func (s *TaskScope) finishWaits(entry *taskEntry, info TaskInfo, text string) error {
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

func (s *TaskScope) subagentAck(ctx context.Context, info TaskInfo, ack any) (Result, error) {
	result, err := subagentResult(ack)
	if err != nil {
		return Result{}, err
	}
	id, _ := ctx.Value(subagentCallKey{}).(string)
	return result, s.recordSubagentCall(ctx, info, id, json.RawMessage(result.Content))
}

// A receipt lives in the existing task history. A missing outcome marks a
// delivered request whose worker stopped before it recorded the answer.
func (s *TaskScope) recordSubagentCall(ctx context.Context, info TaskInfo, id string, value json.RawMessage) error {
	if s.options.Event == nil || id == "" {
		return nil
	}
	return s.options.Event(ctx, TaskEvent{Kind: "subagent.receipt", ID: info.ID, Name: info.Name, Path: info.Path, Role: info.Role, At: time.Now().UnixMilli(), ScriptID: id, Outcome: value})
}

// SubagentRecovery reconciles a pending Code Mode call without resending it.
// The host looks up the latest matching task record in this conversation.
func SubagentRecovery(lookup func(context.Context, string) (TaskEvent, error)) func(context.Context, model.ToolCall) (any, error) {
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
