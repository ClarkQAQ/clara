package server

import (
	"context"
	"errors"
	"strings"

	"clara-cloud/internal/calendar"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
)

var _ clarav1connect.CalendarServiceHandler = (*Server)(nil)

func calendarCall[Req, Res any](s *Server, ctx context.Context, req *connect.Request[Req], run func(string, *Req) (*Res, error)) (*connect.Response[Res], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if s.Calendar == nil {
		return nil, publicConnectError(connect.CodeUnavailable, "calendar_unavailable", "The calendar service is temporarily unavailable")
	}
	value, err := run(account.ID, req.Msg)
	switch {
	case errors.Is(err, calendar.ErrInvalid):
		err = connectError(connect.CodeInvalidArgument, err)
	case errors.Is(err, calendar.ErrNotFound):
		err = connectError(connect.CodeNotFound, calendar.ErrNotFound)
	case errors.Is(err, calendar.ErrConflict):
		err = connectError(connect.CodeAborted, err)
	default:
		err = s.rpcError(ctx, err)
	}
	return response(value, err)
}

func calendarKind(kind v1.CalendarEntryKind) (calendar.Kind, error) {
	switch kind {
	case v1.CalendarEntryKind_CALENDAR_ENTRY_KIND_UNSPECIFIED:
		return "", nil
	case v1.CalendarEntryKind_CALENDAR_ENTRY_KIND_EVENT:
		return calendar.KindEvent, nil
	case v1.CalendarEntryKind_CALENDAR_ENTRY_KIND_TASK:
		return calendar.KindTask, nil
	default:
		return "", calendar.ErrInvalid
	}
}

func calendarListQuery(msg *v1.ListCalendarEntriesRequest) (calendar.ListQuery, error) {
	query := calendar.ListQuery{
		FromDate: msg.FromDate, UntilDate: msg.UntilDate, Query: msg.Query,
		Cursor: msg.Cursor, Limit: int(msg.Limit),
	}
	kind, err := calendarKind(msg.Kind)
	if err != nil {
		return query, err
	}
	query.Kind = kind
	switch msg.Scope {
	case v1.CalendarListScope_CALENDAR_LIST_SCOPE_UNSPECIFIED, v1.CalendarListScope_CALENDAR_LIST_SCOPE_RANGE:
		query.Scope = calendar.ScopeRange
	case v1.CalendarListScope_CALENDAR_LIST_SCOPE_UNSCHEDULED:
		query.Scope = calendar.ScopeUnscheduled
	case v1.CalendarListScope_CALENDAR_LIST_SCOPE_COMPLETED:
		query.Scope = calendar.ScopeCompleted
	case v1.CalendarListScope_CALENDAR_LIST_SCOPE_SEARCH:
		query.Scope = calendar.ScopeSearch
	case v1.CalendarListScope_CALENDAR_LIST_SCOPE_TASKS:
		query.Scope = calendar.ScopeTasks
	default:
		return query, calendar.ErrInvalid
	}
	switch msg.TaskState {
	case v1.CalendarTaskState_CALENDAR_TASK_STATE_UNSPECIFIED:
	case v1.CalendarTaskState_CALENDAR_TASK_STATE_OPEN:
		query.TaskState = calendar.TaskOpen
	case v1.CalendarTaskState_CALENDAR_TASK_STATE_COMPLETED:
		query.TaskState = calendar.TaskCompleted
	case v1.CalendarTaskState_CALENDAR_TASK_STATE_OVERDUE:
		query.TaskState = calendar.TaskOverdue
	default:
		return query, calendar.ErrInvalid
	}
	return query, nil
}

func calendarEntryInput(data *v1.CalendarEntryData) (calendar.EntryData, error) {
	if data == nil {
		return calendar.EntryData{}, calendar.ErrInvalid
	}
	kind, err := calendarKind(data.Kind)
	if err != nil {
		return calendar.EntryData{}, err
	}
	input := calendar.EntryData{Kind: kind, Title: data.Title, Notes: data.Notes, Location: data.Location}
	if data.Timing == nil {
		return input, nil
	}
	switch value := data.Timing.Value.(type) {
	case *v1.CalendarTiming_TimedEvent:
		if value.TimedEvent == nil || value.TimedEvent.StartAt == nil || value.TimedEvent.EndAt == nil {
			return input, calendar.ErrInvalid
		}
		input.StartAt, input.EndAt = value.TimedEvent.StartAt, value.TimedEvent.EndAt
	case *v1.CalendarTiming_AllDayEvent:
		if value.AllDayEvent == nil || value.AllDayEvent.StartDate == "" || value.AllDayEvent.EndDate == "" {
			return input, calendar.ErrInvalid
		}
		input.StartDate, input.EndDate = value.AllDayEvent.StartDate, value.AllDayEvent.EndDate
	case *v1.CalendarTiming_DueAt:
		input.DueAt = &value.DueAt
	case *v1.CalendarTiming_DueDate:
		if value.DueDate == "" {
			return input, calendar.ErrInvalid
		}
		input.DueDate = value.DueDate
	default:
		return input, calendar.ErrInvalid
	}
	return input, nil
}

func asCalendarEntry(value calendar.Entry) *v1.CalendarEntry {
	data := value.Data
	out := &v1.CalendarEntryData{Title: data.Title, Notes: data.Notes}
	switch data.Kind {
	case calendar.KindEvent:
		out.Kind = v1.CalendarEntryKind_CALENDAR_ENTRY_KIND_EVENT
	case calendar.KindTask:
		out.Kind = v1.CalendarEntryKind_CALENDAR_ENTRY_KIND_TASK
	}
	switch {
	case data.StartAt != nil:
		out.Timing = &v1.CalendarTiming{Value: &v1.CalendarTiming_TimedEvent{
			TimedEvent: &v1.CalendarTimedEvent{StartAt: data.StartAt, EndAt: data.EndAt},
		}}
	case data.StartDate != "":
		out.Timing = &v1.CalendarTiming{Value: &v1.CalendarTiming_AllDayEvent{
			AllDayEvent: &v1.CalendarAllDayEvent{StartDate: data.StartDate, EndDate: data.EndDate},
		}}
	case data.DueAt != nil:
		out.Timing = &v1.CalendarTiming{Value: &v1.CalendarTiming_DueAt{DueAt: *data.DueAt}}
	case data.DueDate != "":
		out.Timing = &v1.CalendarTiming{Value: &v1.CalendarTiming_DueDate{DueDate: data.DueDate}}
	}
	return &v1.CalendarEntry{
		Id: value.ID, Version: value.Version, Data: out, CompletedAt: value.CompletedAt,
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}

func asCalendarSettings(value calendar.Settings) *v1.CalendarSettings {
	return &v1.CalendarSettings{Timezone: value.Timezone, Today: value.Today, ShowLunar: value.ShowLunar, Version: value.Version}
}

func (s *Server) ListCalendarEntries(ctx context.Context, req *connect.Request[v1.ListCalendarEntriesRequest]) (*connect.Response[v1.ListCalendarEntriesResponse], error) {
	return calendarCall(s, ctx, req, func(account string, msg *v1.ListCalendarEntriesRequest) (*v1.ListCalendarEntriesResponse, error) {
		query, err := calendarListQuery(msg)
		if err != nil {
			return nil, err
		}
		page, err := s.Calendar.List(ctx, account, query)
		if err != nil {
			return nil, err
		}
		out := &v1.ListCalendarEntriesResponse{NextCursor: page.NextCursor, Settings: asCalendarSettings(page.Settings)}
		for _, entry := range page.Entries {
			out.Entries = append(out.Entries, asCalendarEntry(entry))
		}
		return out, nil
	})
}

func (s *Server) GetCalendarEntry(ctx context.Context, req *connect.Request[v1.GetCalendarEntryRequest]) (*connect.Response[v1.CalendarEntry], error) {
	return calendarCall(s, ctx, req, func(account string, msg *v1.GetCalendarEntryRequest) (*v1.CalendarEntry, error) {
		entry, err := s.Calendar.Get(ctx, account, msg.Id)
		return asCalendarEntry(entry), err
	})
}

func calendarWrite(operationID string, run func(string) (calendar.Mutation, error)) (*v1.CalendarMutation, error) {
	if operationID == "" || operationID != strings.TrimSpace(operationID) {
		return nil, calendar.ErrInvalid
	}
	value, err := run("web:" + operationID)
	return &v1.CalendarMutation{Id: value.ID, Version: value.Version}, err
}

func (s *Server) CreateCalendarEntry(ctx context.Context, req *connect.Request[v1.CreateCalendarEntryRequest]) (*connect.Response[v1.CalendarMutation], error) {
	return calendarCall(s, ctx, req, func(account string, msg *v1.CreateCalendarEntryRequest) (*v1.CalendarMutation, error) {
		data, err := calendarEntryInput(msg.Data)
		if err != nil {
			return nil, err
		}
		return calendarWrite(msg.OperationId, func(operation string) (calendar.Mutation, error) {
			return s.Calendar.Create(ctx, account, operation, data)
		})
	})
}

func (s *Server) UpdateCalendarEntry(ctx context.Context, req *connect.Request[v1.UpdateCalendarEntryRequest]) (*connect.Response[v1.CalendarMutation], error) {
	return calendarCall(s, ctx, req, func(account string, msg *v1.UpdateCalendarEntryRequest) (*v1.CalendarMutation, error) {
		data, err := calendarEntryInput(msg.Data)
		if err != nil {
			return nil, err
		}
		return calendarWrite(msg.OperationId, func(operation string) (calendar.Mutation, error) {
			return s.Calendar.Update(ctx, account, operation, msg.Id, msg.Version, data)
		})
	})
}

func (s *Server) DeleteCalendarEntry(ctx context.Context, req *connect.Request[v1.DeleteCalendarEntryRequest]) (*connect.Response[v1.CalendarMutation], error) {
	return calendarCall(s, ctx, req, func(account string, msg *v1.DeleteCalendarEntryRequest) (*v1.CalendarMutation, error) {
		return calendarWrite(msg.OperationId, func(operation string) (calendar.Mutation, error) {
			return s.Calendar.Delete(ctx, account, operation, msg.Id, msg.Version)
		})
	})
}

func (s *Server) SetCalendarTaskCompleted(ctx context.Context, req *connect.Request[v1.SetCalendarTaskCompletedRequest]) (*connect.Response[v1.CalendarMutation], error) {
	return calendarCall(s, ctx, req, func(account string, msg *v1.SetCalendarTaskCompletedRequest) (*v1.CalendarMutation, error) {
		return calendarWrite(msg.OperationId, func(operation string) (calendar.Mutation, error) {
			return s.Calendar.SetCompleted(ctx, account, operation, msg.Id, msg.Version, msg.Completed)
		})
	})
}

func (s *Server) GetCalendarSettings(ctx context.Context, req *connect.Request[v1.GetCalendarSettingsRequest]) (*connect.Response[v1.CalendarSettings], error) {
	return calendarCall(s, ctx, req, func(account string, _ *v1.GetCalendarSettingsRequest) (*v1.CalendarSettings, error) {
		settings, err := s.Calendar.GetSettings(ctx, account)
		return asCalendarSettings(settings), err
	})
}

func (s *Server) UpdateCalendarSettings(ctx context.Context, req *connect.Request[v1.UpdateCalendarSettingsRequest]) (*connect.Response[v1.CalendarSettings], error) {
	return calendarCall(s, ctx, req, func(account string, msg *v1.UpdateCalendarSettingsRequest) (*v1.CalendarSettings, error) {
		settings, err := s.Calendar.UpdateSettings(ctx, account, msg.Version, msg.Timezone, msg.ShowLunar)
		return asCalendarSettings(settings), err
	})
}
