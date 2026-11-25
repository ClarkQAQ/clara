package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"clara-cloud/ent"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/calendar"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

const (
	calendarListToolName     = "calendar_list"
	calendarGetToolName      = "calendar_get"
	calendarCreateToolName   = "calendar_create"
	calendarUpdateToolName   = "calendar_update"
	calendarCompleteToolName = "calendar_set_completed"
	calendarDeleteToolName   = "calendar_delete"
)

var calendarToolNames = []string{
	calendarListToolName, calendarGetToolName, calendarCreateToolName,
	calendarUpdateToolName, calendarCompleteToolName, calendarDeleteToolName,
}

type calendarToolEntryData struct {
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Notes     string `json:"notes,omitempty"`
	StartDate string `json:"start_date,omitempty"`
	EndDate   string `json:"end_date,omitempty"`
	StartAt   string `json:"start_at,omitempty"`
	EndAt     string `json:"end_at,omitempty"`
	DueDate   string `json:"due_date,omitempty"`
	DueAt     string `json:"due_at,omitempty"`
}

func (in calendarToolEntryData) entryData(legacyLocation string) (calendar.EntryData, error) {
	data := calendar.EntryData{
		Kind: calendar.Kind(in.Kind), Title: in.Title, Notes: in.Notes, Location: legacyLocation,
		StartDate: in.StartDate, EndDate: in.EndDate, DueDate: in.DueDate,
	}
	for _, field := range []struct {
		name, value string
		target      **int64
	}{
		{"start_at", in.StartAt, &data.StartAt},
		{"end_at", in.EndAt, &data.EndAt},
		{"due_at", in.DueAt, &data.DueAt},
	} {
		if field.value == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, field.value)
		if err != nil {
			return calendar.EntryData{}, fmt.Errorf("%w. %s must be an RFC 3339 date-time with a UTC offset", calendar.ErrInvalid, field.name)
		}
		value := at.UnixMilli()
		*field.target = &value
	}
	return data, nil
}

type calendarToolEntry struct {
	calendarToolEntryData
	ID          string `json:"id"`
	Version     int64  `json:"version"`
	CompletedAt string `json:"completed_at,omitempty"`
}

func calendarEntryForTool(entry calendar.Entry, zone *time.Location, includeNotes bool) calendarToolEntry {
	format := func(at *int64) string {
		if at == nil {
			return ""
		}
		return time.UnixMilli(*at).In(zone).Format(time.RFC3339Nano)
	}
	data := entry.Data
	result := calendarToolEntry{
		ID: entry.ID, Version: entry.Version, CompletedAt: format(entry.CompletedAt),
		calendarToolEntryData: calendarToolEntryData{
			Kind: string(data.Kind), Title: data.Title,
			StartDate: data.StartDate, EndDate: data.EndDate, DueDate: data.DueDate,
			StartAt: format(data.StartAt), EndAt: format(data.EndAt), DueAt: format(data.DueAt),
		},
	}
	if includeNotes {
		result.Notes = data.Notes
	}
	return result
}

type calendarToolListInput struct {
	Scope     string `json:"scope,omitempty"`
	FromDate  string `json:"from_date,omitempty"`
	UntilDate string `json:"until_date,omitempty"`
	Query     string `json:"query,omitempty"`
	Kind      string `json:"kind,omitempty"`
	TaskState string `json:"task_state,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type calendarToolRef struct {
	ID string `json:"id"`
}

type calendarToolVersion struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

type calendarToolUpdate struct {
	ID      string                `json:"id"`
	Version int64                 `json:"version"`
	Entry   calendarToolEntryData `json:"entry"`
}

type calendarToolCompletion struct {
	ID        string `json:"id"`
	Version   int64  `json:"version"`
	Completed bool   `json:"completed"`
}

type calendarToolMutation struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

func calendarToolResult(value any, err error) (tool.Result, error) {
	switch {
	case errors.Is(err, calendar.ErrInvalid):
		return tool.ErrorResult(err.Error()), nil
	case errors.Is(err, calendar.ErrNotFound):
		return tool.ErrorResult("This calendar entry is unavailable."), nil
	case errors.Is(err, calendar.ErrConflict):
		return tool.ErrorResult("The calendar entry changed. Read its current version before retrying."), nil
	case err != nil:
		return tool.Result{}, err
	default:
		return resultJSON(value)
	}
}

func calendarToolTimezone(settings calendar.Settings) *time.Location {
	zone, err := time.LoadLocation(settings.Timezone)
	if err != nil {
		return time.UTC
	}
	return zone
}

func (s *Service) calendarReadTools(account string) []tool.Tool {
	list := tool.Func(tool.Definition{
		Name: calendarListToolName, Description: prompts.MustRender("calendar-list-tool", nil),
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in calendarToolListInput) (tool.Result, error) {
		limit := in.Limit
		if limit == 0 {
			limit = 20
		}
		page, err := s.Calendar.List(ctx, account, calendar.ListQuery{
			Scope: calendar.Scope(in.Scope), FromDate: in.FromDate, UntilDate: in.UntilDate,
			Query: in.Query, Kind: calendar.Kind(in.Kind), TaskState: calendar.TaskState(in.TaskState),
			Cursor: in.Cursor, Limit: min(limit, 30),
		})
		if err != nil {
			return calendarToolResult(nil, err)
		}
		zone := calendarToolTimezone(page.Settings)
		entries := make([]calendarToolEntry, 0, len(page.Entries))
		for _, entry := range page.Entries {
			entries = append(entries, calendarEntryForTool(entry, zone, false))
		}
		return resultJSON(struct {
			Entries    []calendarToolEntry `json:"entries"`
			NextCursor string              `json:"next_cursor,omitempty"`
			Timezone   string              `json:"timezone"`
			Today      string              `json:"today"`
		}{Entries: entries, NextCursor: page.NextCursor, Timezone: page.Settings.Timezone, Today: page.Settings.Today})
	})
	get := tool.Func(tool.Definition{
		Name: calendarGetToolName, Description: prompts.MustRender("calendar-get-tool", nil),
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in calendarToolRef) (tool.Result, error) {
		entry, err := s.Calendar.Get(ctx, account, in.ID)
		if err != nil {
			return calendarToolResult(nil, err)
		}
		settings, err := s.Calendar.GetSettings(ctx, account)
		if err != nil {
			return calendarToolResult(nil, err)
		}
		return resultJSON(calendarEntryForTool(entry, calendarToolTimezone(settings), true))
	})
	return []tool.Tool{list, get}
}

type calendarOperationKey struct{}

type calendarMutationCall struct {
	operationID, legacyLocation string
}

func calendarMutationOperation(turn, callID string) string {
	return "agent:" + turn + ":" + callID
}

func calendarMutationTool[Input any](j job, name, description string, effect tool.Effect,
	mutate func(context.Context, calendarMutationCall, Input) (calendar.Mutation, error),
) tool.Tool {
	base := tool.Func(tool.Definition{
		Name: name, Description: description, Effects: []tool.Effect{effect},
	}, func(ctx context.Context, in Input) (tool.Result, error) {
		operation, _ := ctx.Value(calendarOperationKey{}).(calendarMutationCall)
		result, err := mutate(ctx, operation, in)
		return calendarToolResult(calendarToolMutation(result), err)
	})
	return callTool{Tool: base, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		if call.ID == "" || j.turn == "" {
			return tool.ErrorResult("Calendar mutations require a live tool call."), nil
		}
		operation := calendarMutationCall{operationID: calendarMutationOperation(j.turn, call.ID)}
		if name == calendarCreateToolName || name == calendarUpdateToolName {
			call.Input, operation.legacyLocation = splitLegacyCalendarLocation(call.Input, name == calendarUpdateToolName)
		}
		return base.Run(context.WithValue(ctx, calendarOperationKey{}, operation), call)
	}}
}

// Remove location before schema validation, keeping its string value for legacy receipts.
func splitLegacyCalendarLocation(input string, nested bool) (string, string) {
	// Preserve the tool framework's 8 MiB input limit.
	if len(input) > 8<<20 {
		return input, ""
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal([]byte(input), &payload) != nil {
		return input, ""
	}
	fields := payload
	if nested {
		fields = nil
		if json.Unmarshal(payload["entry"], &fields) != nil {
			return input, ""
		}
	}
	location, found := fields["location"]
	if !found {
		return input, ""
	}
	var legacyLocation string
	_ = json.Unmarshal(location, &legacyLocation)
	delete(fields, "location")
	if nested {
		payload["entry"], _ = json.Marshal(fields)
	}
	updated, _ := json.Marshal(payload)
	return string(updated), legacyLocation
}

func (s *Service) calendarWriteTools(j job) []tool.Tool {
	create := calendarMutationTool(j, calendarCreateToolName, prompts.MustRender("calendar-create-tool", nil), tool.EffectWrite,
		func(ctx context.Context, operation calendarMutationCall, in calendarToolEntryData) (calendar.Mutation, error) {
			data, err := in.entryData(operation.legacyLocation)
			if err != nil {
				return calendar.Mutation{}, err
			}
			return s.Calendar.Create(ctx, j.account, operation.operationID, data)
		})
	update := calendarMutationTool(j, calendarUpdateToolName, prompts.MustRender("calendar-update-tool", nil), tool.EffectWrite,
		func(ctx context.Context, operation calendarMutationCall, in calendarToolUpdate) (calendar.Mutation, error) {
			data, err := in.Entry.entryData(operation.legacyLocation)
			if err != nil {
				return calendar.Mutation{}, err
			}
			return s.Calendar.Update(ctx, j.account, operation.operationID, in.ID, in.Version, data)
		})
	complete := calendarMutationTool(j, calendarCompleteToolName, prompts.MustRender("calendar-complete-tool", nil), tool.EffectWrite,
		func(ctx context.Context, operation calendarMutationCall, in calendarToolCompletion) (calendar.Mutation, error) {
			return s.Calendar.SetCompleted(ctx, j.account, operation.operationID, in.ID, in.Version, in.Completed)
		})
	remove := calendarMutationTool(j, calendarDeleteToolName, prompts.MustRender("calendar-delete-tool", nil), tool.EffectDelete,
		func(ctx context.Context, operation calendarMutationCall, in calendarToolVersion) (calendar.Mutation, error) {
			return s.Calendar.Delete(ctx, j.account, operation.operationID, in.ID, in.Version)
		})
	return []tool.Tool{create, update, complete, remove}
}

func isCalendarTool(name string) bool {
	return slices.Contains(calendarToolNames, name)
}

func calendarWriteTool(name string) bool {
	switch name {
	case calendarCreateToolName, calendarUpdateToolName, calendarCompleteToolName, calendarDeleteToolName:
		return true
	default:
		return false
	}
}

func calendarModelContext(ctx context.Context, messages []model.Message) context.Context {
	ctx = relay.WithPrivateResponseTool(ctx, calendarToolNames...)
	for _, message := range messages {
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !call.ProviderExecuted && isCalendarTool(call.ToolName) {
				return relay.WithoutRequestBodyLogging(ctx)
			}
		}
	}
	return ctx
}

func (s *Service) recoverCalendarMutations(ctx context.Context, client *ent.Client, j job, state *checkpoint) error {
	if s.Calendar == nil {
		return nil
	}
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted || !calendarWriteTool(call.ToolName) ||
				!state.Effects[call.ToolCallID] || state.savedToolResult(call.ToolCallID).Output != nil {
				continue
			}
			result, err := s.Calendar.RecoverMutationWithClient(ctx, client, j.account, calendarMutationOperation(j.turn, call.ToolCallID))
			var output model.ToolResultOutputContent
			switch {
			case errors.Is(err, calendar.ErrNotFound), errors.Is(err, calendar.ErrInvalid):
				output = model.ToolResultOutputContentError{Error: errors.New("The calendar change was not committed. Read the current state before retrying.")}
			case err != nil:
				return err
			default:
				receipt, err := resultJSON(calendarToolMutation(result))
				if err != nil {
					return err
				}
				output = model.ToolResultOutputContentText{Text: receipt.Content}
			}
			state.saveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: output})
		}
	}
	return nil
}
