package server

import (
	"net/http/httptest"
	"testing"
	"time"

	"clara-cloud/internal/auth"
	"clara-cloud/internal/calendar"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestCalendarConnect(t *testing.T) {
	forEachServerDatabase(t, checkCalendarConnect)
}

func checkCalendarConnect(t *testing.T, db *entstore.Store) {
	ctx := t.Context()
	accounts := auth.Service{DB: db, Config: config.Env{SessionTTL: time.Hour}}
	owner := seedServerAccount(t, ctx, db, "owner@calendar.test", false)
	other := seedServerAccount(t, ctx, db, "other@calendar.test", true)
	ownerToken, err := accounts.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, err := accounts.Issue(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	app := &Server{Auth: accounts, Calendar: calendar.New(db)}
	site := httptest.NewServer(app.Handler(config.Env{}))
	t.Cleanup(site.Close)
	client := clarav1connect.NewCalendarServiceClient(site.Client(), site.URL+"/api/rpc", connect.WithProtoJSON())

	if _, err := client.GetCalendarSettings(ctx, connect.NewRequest(&v1.GetCalendarSettingsRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("anonymous request: %v", err)
	}
	settings, err := client.UpdateCalendarSettings(ctx, preferenceRequest(&v1.UpdateCalendarSettingsRequest{
		Timezone: "America/New_York", ShowLunar: true,
	}, ownerToken))
	if err != nil || !settings.Msg.ShowLunar || settings.Msg.Version != 1 || settings.Msg.Timezone != "America/New_York" {
		t.Fatalf("update settings: %v, %v", settings, err)
	}
	otherSettings, err := client.GetCalendarSettings(ctx, preferenceRequest(&v1.GetCalendarSettingsRequest{}, otherToken))
	if err != nil || otherSettings.Msg.ShowLunar || otherSettings.Msg.Version != 0 || otherSettings.Msg.Timezone != "Asia/Shanghai" {
		t.Fatalf("isolated settings: %v, %v", otherSettings, err)
	}

	const taskKind = v1.CalendarEntryKind_CALENDAR_ENTRY_KIND_TASK
	draft := &v1.CreateCalendarEntryRequest{OperationId: "same-create", Data: &v1.CalendarEntryData{Kind: taskKind, Title: "\u51c6\u5907\u53d1\u5e03"}}
	created, err := client.CreateCalendarEntry(ctx, preferenceRequest(draft, ownerToken))
	if err != nil {
		t.Fatal(err)
	}
	entryID, version := created.Msg.Id, created.Msg.Version
	if entryID == "" || version != 1 {
		t.Fatalf("create result: %v", created.Msg)
	}
	retried, err := client.CreateCalendarEntry(ctx, preferenceRequest(draft, ownerToken))
	if err != nil || !proto.Equal(retried.Msg, created.Msg) {
		t.Fatalf("create replay: %v, %v", retried, err)
	}
	key := &v1.GetCalendarEntryRequest{Id: entryID}
	if _, err := client.GetCalendarEntry(ctx, preferenceRequest(key, otherToken)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account read: %v", err)
	}
	if _, err := client.DeleteCalendarEntry(ctx, preferenceRequest(&v1.DeleteCalendarEntryRequest{
		Id: entryID, Version: version, OperationId: "foreign-delete",
	}, otherToken)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account delete: %v", err)
	}
	completed, err := client.SetCalendarTaskCompleted(ctx, preferenceRequest(&v1.SetCalendarTaskCompletedRequest{
		Id: entryID, Version: version, OperationId: "complete", Completed: true,
	}, ownerToken))
	if err != nil || completed.Msg.Version != version+1 {
		t.Fatalf("complete task: %v, %v", completed, err)
	}
	_, err = client.UpdateCalendarEntry(ctx, preferenceRequest(&v1.UpdateCalendarEntryRequest{
		Id: entryID, Version: version, OperationId: "stale-update", Data: draft.Data,
	}, ownerToken))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale version: %v", err)
	}
	listed, err := client.ListCalendarEntries(ctx, preferenceRequest(&v1.ListCalendarEntriesRequest{
		Scope: v1.CalendarListScope_CALENDAR_LIST_SCOPE_COMPLETED,
	}, ownerToken))
	if err != nil || len(listed.Msg.Entries) != 1 || listed.Msg.Entries[0].CompletedAt == nil || listed.Msg.Entries[0].Data.Timing != nil {
		t.Fatalf("completed unscheduled task: %v, %v", listed, err)
	}
	_, err = client.SetCalendarTaskCompleted(ctx, preferenceRequest(&v1.SetCalendarTaskCompletedRequest{
		Id: entryID, Version: completed.Msg.Version, OperationId: "reopen",
	}, ownerToken))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := client.GetCalendarEntry(ctx, preferenceRequest(key, ownerToken))
	if err != nil || entry.Msg.CompletedAt != nil {
		t.Fatalf("reopen task: %v, %v", entry, err)
	}

	timed := &v1.CalendarTimedEvent{EndAt: proto.Int64(60_000)}
	event := &v1.CreateCalendarEntryRequest{OperationId: "epoch-event", Data: &v1.CalendarEntryData{
		Kind: v1.CalendarEntryKind_CALENDAR_ENTRY_KIND_EVENT, Title: "Epoch", Location: "legacy-only-location",
		Timing: &v1.CalendarTiming{Value: &v1.CalendarTiming_TimedEvent{TimedEvent: timed}},
	}}
	if _, err := client.CreateCalendarEntry(ctx, preferenceRequest(event, ownerToken)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("missing start time: %v", err)
	}
	timed.StartAt = proto.Int64(0)
	savedEvent, err := client.CreateCalendarEntry(ctx, preferenceRequest(event, ownerToken))
	if err != nil {
		t.Fatal(err)
	}
	readEvent, err := client.GetCalendarEntry(ctx, preferenceRequest(&v1.GetCalendarEntryRequest{Id: savedEvent.Msg.Id}, ownerToken))
	wantEvent := proto.Clone(event.Data).(*v1.CalendarEntryData)
	wantEvent.Location = ""
	if err != nil || !proto.Equal(wantEvent, readEvent.Msg.Data) {
		t.Fatalf("epoch round trip: %v, %v", readEvent, err)
	}

	reminder := proto.Clone(draft.Data).(*v1.CalendarEntryData)
	reminder.Timing = &v1.CalendarTiming{Value: &v1.CalendarTiming_DueDate{DueDate: "1970-01-01"}}
	if _, err := client.UpdateCalendarEntry(ctx, preferenceRequest(&v1.UpdateCalendarEntryRequest{
		Id: entryID, Version: entry.Msg.Version, OperationId: "schedule-reminder", Data: reminder,
	}, ownerToken)); err != nil {
		t.Fatal(err)
	}
	const remindersScope = v1.CalendarListScope_CALENDAR_LIST_SCOPE_TASKS
	for _, test := range []struct {
		name   string
		query  *v1.ListCalendarEntriesRequest
		wantID string
	}{
		{"all reminders", &v1.ListCalendarEntriesRequest{Scope: remindersScope}, entryID},
		{"overdue reminders", &v1.ListCalendarEntriesRequest{
			Scope: remindersScope, TaskState: v1.CalendarTaskState_CALENDAR_TASK_STATE_OVERDUE, Query: reminder.Title,
		}, entryID},
		{"unscheduled reminders", &v1.ListCalendarEntriesRequest{Scope: v1.CalendarListScope_CALENDAR_LIST_SCOPE_UNSCHEDULED}, ""},
		{"events only", &v1.ListCalendarEntriesRequest{
			Scope: v1.CalendarListScope_CALENDAR_LIST_SCOPE_RANGE, FromDate: "1969-12-31", UntilDate: "1970-01-02", Kind: event.Data.Kind,
		}, savedEvent.Msg.Id},
		{"ignore legacy location in search", &v1.ListCalendarEntriesRequest{
			Scope: v1.CalendarListScope_CALENDAR_LIST_SCOPE_SEARCH, Kind: event.Data.Kind, Query: event.Data.Location,
		}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := client.ListCalendarEntries(t.Context(), preferenceRequest(test.query, ownerToken))
			if err != nil {
				t.Fatal(err)
			}
			entries := response.Msg.Entries
			if test.wantID == "" {
				if len(entries) != 0 {
					t.Fatalf("expected empty list, got %v", entries)
				}
			} else if len(entries) != 1 || entries[0].Id != test.wantID {
				t.Fatalf("expected entry %s, got %v", test.wantID, entries)
			}
		})
	}
}
