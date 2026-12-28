package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/agent/prompts"
	"clara/internal/calendar"
	"clara/pkg/model"
	"clara/pkg/tool"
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
	Kind    string `json:"kind" enum:"task"`
	Title   string `json:"title" minLength:"1" description:"One line, at most 200 characters after trimming."`
	Notes   string `json:"notes,omitempty" maxLength:"16000"`
	DueDate string `json:"due_date,omitempty" description:"YYYY-MM-DD. Omit due_at."`
	DueAt   string `json:"due_at,omitempty" description:"RFC 3339 with offset. Omit due_date."`
}

type calendarToolPage struct {
	Entries    []calendarToolEntry `json:"entries"`
	NextCursor string              `json:"next_cursor,omitempty"`
	Timezone   string              `json:"timezone"`
	Today      string              `json:"today"`
}

func (in calendarToolEntryData) entryData() (calendar.EntryData, error) {
	data := calendar.EntryData{Kind: calendar.Kind(in.Kind), Title: in.Title, Notes: in.Notes, DueDate: in.DueDate}
	if in.DueDate != "" && in.DueAt != "" {
		return data, fmt.Errorf("%w: choose either due_date or due_at, not both", calendar.ErrInvalid)
	}
	if in.DueAt != "" {
		at, err := time.Parse(time.RFC3339Nano, in.DueAt)
		if err != nil {
			return data, fmt.Errorf("%w: due_at requires an RFC 3339 date-time", calendar.ErrInvalid)
		}
		due := at.UnixMilli()
		data.DueAt = &due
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
			DueDate: data.DueDate,
			DueAt:   format(data.DueAt),
		},
	}
	if includeNotes {
		result.Notes = data.Notes
	}
	return result
}

type calendarToolListInput struct {
	Scope     string `json:"scope,omitempty" enum:"tasks,unscheduled,completed,range,search" description:"range requires both dates. search requires query."`
	FromDate  string `json:"from_date,omitempty" description:"Inclusive YYYY-MM-DD. Requires until_date."`
	UntilDate string `json:"until_date,omitempty" description:"Exclusive YYYY-MM-DD. Requires from_date, at most 380 days earlier."`
	Query     string `json:"query,omitempty" description:"Single line, at most 200 characters after trimming."`
	Kind      string `json:"kind,omitempty" enum:"task"`
	TaskState string `json:"task_state,omitempty" enum:"open,completed,overdue"`
	Cursor    string `json:"cursor,omitempty"`
	Limit     int    `json:"limit,omitempty" minimum:"0" description:"Page size, default 20, capped at 30."`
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
		Name: calendarListToolName, OutputSchema: tool.ResultSchema[calendarToolPage](), Description: prompts.MustRender("calendar-list-tool", nil),
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in calendarToolListInput) (tool.Result, error) {
		if (in.Scope == "range" || in.FromDate != "" || in.UntilDate != "") && (in.FromDate == "" || in.UntilDate == "") {
			return tool.ErrorResult("Provide both from_date and until_date (exclusive) for a date range."), nil
		}
		if in.Scope == "search" && strings.TrimSpace(in.Query) == "" {
			return tool.ErrorResult("scope=search requires a nonempty query."), nil
		}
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
		return resultJSON(calendarToolPage{Entries: entries, NextCursor: page.NextCursor, Timezone: page.Settings.Timezone, Today: page.Settings.Today})
	})
	get := tool.Func(tool.Definition{
		Name: calendarGetToolName, OutputSchema: tool.ResultSchema[calendarToolEntry](), Description: prompts.MustRender("calendar-get-tool", nil),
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

type calendarMutationCall struct {
	operationID string
}

func calendarMutationOperation(turn, callID string) string {
	return "agent:" + turn + ":" + callID
}

func calendarMutationTool[Input any](j job, name, description string, effect tool.Effect,
	mutate func(context.Context, calendarMutationCall, Input) (calendar.Mutation, error),
) tool.Tool {
	return tool.FuncWithCall(tool.Definition{
		Name: name, OutputSchema: tool.ResultSchema[calendarToolMutation](), Description: description, Effects: []tool.Effect{effect},
	}, func(ctx context.Context, in Input, call model.ToolCall) (tool.Result, error) {
		if call.ID == "" || j.turn == "" {
			return tool.ErrorResult("Calendar mutations require a live tool call."), nil
		}
		operation := calendarMutationCall{operationID: calendarMutationOperation(j.turn, call.ID)}
		result, err := mutate(ctx, operation, in)
		return calendarToolResult(calendarToolMutation(result), err)
	})
}

func (s *Service) calendarWriteTools(j job) []tool.Tool {
	create := calendarMutationTool(j, calendarCreateToolName, prompts.MustRender("calendar-create-tool", nil), tool.EffectWrite,
		func(ctx context.Context, operation calendarMutationCall, in calendarToolEntryData) (calendar.Mutation, error) {
			data, err := in.entryData()
			if err != nil {
				return calendar.Mutation{}, err
			}
			return s.Calendar.Create(ctx, j.account, operation.operationID, data)
		})
	update := calendarMutationTool(j, calendarUpdateToolName, prompts.MustRender("calendar-update-tool", nil), tool.EffectWrite,
		func(ctx context.Context, operation calendarMutationCall, in calendarToolUpdate) (calendar.Mutation, error) {
			data, err := in.Entry.entryData()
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
