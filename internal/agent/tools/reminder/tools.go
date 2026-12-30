// Package reminder provides calendar-backed task tools for Cloud agents.
package reminder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"clara/internal/agent/prompts"
	turnstate "clara/internal/agent/turn"
	"clara/internal/calendar"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

const (
	List         = "clara__reminder__list"
	Read         = "clara__reminder__read"
	Make         = "clara__reminder__make"
	Configure    = "clara__reminder__configure"
	SetCompleted = "clara__reminder__set_completed"
	Remove       = "clara__reminder__remove"
)

var Names = []string{
	List, Read, Make,
	Configure, SetCompleted, Remove,
}

type EntryData struct {
	Kind    string `json:"kind" enum:"task"`
	Title   string `json:"title" minLength:"1" description:"One line, at most 200 characters after trimming."`
	Notes   string `json:"notes,omitempty" maxLength:"16000"`
	DueDate string `json:"due_date,omitempty" description:"YYYY-MM-DD. Omit due_at."`
	DueAt   string `json:"due_at,omitempty" description:"RFC 3339 with offset. Omit due_date."`
}

type Page struct {
	Entries    []Entry `json:"entries"`
	NextCursor string  `json:"next_cursor,omitempty"`
	Timezone   string  `json:"timezone"`
	Today      string  `json:"today"`
}

func (in EntryData) entryData() (calendar.EntryData, error) {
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

type Entry struct {
	EntryData
	ID          string `json:"id"`
	Version     int64  `json:"version"`
	CompletedAt string `json:"completed_at,omitempty"`
}

func entryForTool(entry calendar.Entry, zone *time.Location, includeNotes bool) Entry {
	format := func(at *int64) string {
		if at == nil {
			return ""
		}
		return time.UnixMilli(*at).In(zone).Format(time.RFC3339Nano)
	}
	data := entry.Data
	result := Entry{
		ID: entry.ID, Version: entry.Version, CompletedAt: format(entry.CompletedAt),
		EntryData: EntryData{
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

type listInput struct {
	Scope     string `json:"scope,omitempty" enum:"tasks,unscheduled,completed,range,search" description:"range requires both dates. search requires query."`
	FromDate  string `json:"from_date,omitempty" description:"Inclusive YYYY-MM-DD. Requires until_date."`
	UntilDate string `json:"until_date,omitempty" description:"Exclusive YYYY-MM-DD. Requires from_date, at most 380 days earlier."`
	Query     string `json:"query,omitempty" description:"Single line, at most 200 characters after trimming."`
	Kind      string `json:"kind,omitempty" enum:"task"`
	TaskState string `json:"task_state,omitempty" enum:"open,completed,overdue"`
	Cursor    string `json:"cursor,omitempty"`
	Limit     int    `json:"limit,omitempty" minimum:"0" description:"Page size, default 20, capped at 30."`
}

type Ref struct {
	ID string `json:"id"`
}

type Version struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

type update struct {
	ID      string    `json:"id"`
	Version int64     `json:"version"`
	Entry   EntryData `json:"entry"`
}

type completion struct {
	ID        string `json:"id"`
	Version   int64  `json:"version"`
	Completed bool   `json:"completed"`
}

type Mutation struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

func resultForTool(value any, err error) (tool.Result, error) {
	switch {
	case errors.Is(err, calendar.ErrInvalid):
		return tool.ErrorResult(err.Error()), nil
	case errors.Is(err, calendar.ErrNotFound):
		return tool.ErrorResult("This reminder is unavailable."), nil
	case errors.Is(err, calendar.ErrConflict):
		return tool.ErrorResult("The reminder changed. Use clara__reminder__read for its current version before retrying."), nil
	case err != nil:
		return tool.Result{}, err
	default:
		raw, err := json.Marshal(value)
		out := tool.TextResult(string(raw))
		out.ScriptValue = value
		return out, err
	}
}

func timezone(settings calendar.Settings) *time.Location {
	zone, err := time.LoadLocation(settings.Timezone)
	if err != nil {
		return time.UTC
	}
	return zone
}

func (s *Service) Read(account string) []tool.Tool {
	service := s.Calendar
	if service == nil {
		return nil
	}
	list := tool.Func(tool.Definition{
		Name: List, OutputSchema: tool.ResultSchema[Page](), Description: prompts.MustRender("calendar-list-tool", nil),
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in listInput) (tool.Result, error) {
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
		page, err := service.List(ctx, account, calendar.ListQuery{
			Scope: calendar.Scope(in.Scope), FromDate: in.FromDate, UntilDate: in.UntilDate,
			Query: in.Query, Kind: calendar.Kind(in.Kind), TaskState: calendar.TaskState(in.TaskState),
			Cursor: in.Cursor, Limit: min(limit, 30),
		})
		if err != nil {
			return resultForTool(nil, err)
		}
		zone := timezone(page.Settings)
		entries := make([]Entry, 0, len(page.Entries))
		for _, entry := range page.Entries {
			entries = append(entries, entryForTool(entry, zone, false))
		}
		return resultForTool(Page{Entries: entries, NextCursor: page.NextCursor, Timezone: page.Settings.Timezone, Today: page.Settings.Today}, nil)
	})
	get := tool.Func(tool.Definition{
		Name: Read, OutputSchema: tool.ResultSchema[Entry](), Description: prompts.MustRender("calendar-get-tool", nil),
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in Ref) (tool.Result, error) {
		entry, err := service.Get(ctx, account, in.ID)
		if err != nil {
			return resultForTool(nil, err)
		}
		settings, err := service.GetSettings(ctx, account)
		if err != nil {
			return resultForTool(nil, err)
		}
		return resultForTool(entryForTool(entry, timezone(settings), true), nil)
	})
	return []tool.Tool{list, get}
}

func operationID(turn, callID string) string {
	return id.Derive("reminder", "agent.calendar", turn+"\x00"+callID)
}

func mutationTool[Input any](turn, name, description string, effect tool.Effect,
	mutate func(context.Context, string, Input) (calendar.Mutation, error),
) tool.Tool {
	return tool.FuncWithCall(tool.Definition{
		Name: name, OutputSchema: tool.ResultSchema[Mutation](), Description: description, Effects: []tool.Effect{effect},
	}, func(ctx context.Context, in Input, call model.ToolCall) (tool.Result, error) {
		if call.ID == "" || turn == "" {
			return tool.ErrorResult("Calendar mutations require a live tool call."), nil
		}
		operation := operationID(turn, core.ScriptRequestID(ctx, call.ID))
		result, err := mutate(ctx, operation, in)
		return resultForTool(Mutation(result), err)
	})
}

func (s *Service) Write(j turnstate.Job) []tool.Tool {
	service := s.Calendar
	if service == nil {
		return nil
	}
	account, turn := j.Account, j.Turn
	create := mutationTool(turn, Make, prompts.MustRender("calendar-create-tool", nil), tool.EffectWrite,
		func(ctx context.Context, operation string, in EntryData) (calendar.Mutation, error) {
			data, err := in.entryData()
			if err != nil {
				return calendar.Mutation{}, err
			}
			return service.Create(ctx, account, operation, data)
		})
	update := mutationTool(turn, Configure, prompts.MustRender("calendar-update-tool", nil), tool.EffectWrite,
		func(ctx context.Context, operation string, in update) (calendar.Mutation, error) {
			data, err := in.Entry.entryData()
			if err != nil {
				return calendar.Mutation{}, err
			}
			return service.Update(ctx, account, operation, in.ID, in.Version, data)
		})
	complete := mutationTool(turn, SetCompleted, prompts.MustRender("calendar-complete-tool", nil), tool.EffectWrite,
		func(ctx context.Context, operation string, in completion) (calendar.Mutation, error) {
			return service.SetCompleted(ctx, account, operation, in.ID, in.Version, in.Completed)
		})
	remove := mutationTool(turn, Remove, prompts.MustRender("calendar-delete-tool", nil), tool.EffectDelete,
		func(ctx context.Context, operation string, in Version) (calendar.Mutation, error) {
			return service.Delete(ctx, account, operation, in.ID, in.Version)
		})
	return []tool.Tool{create, update, complete, remove}
}

func Contains(name string) bool {
	return slices.Contains(Names, name)
}

func Writes(name string) bool {
	switch name {
	case Make, Configure, SetCompleted, Remove:
		return true
	default:
		return false
	}
}
