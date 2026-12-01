package agent

import (
	"context"
	"encoding/json"
	"testing"

	"clara-cloud/internal/db/entstore"
	"clara-code/pkg/model"
)

func TestHeartbeatFollowReceipts(t *testing.T) {
	s := testService(t)
	check := func(want bool, call func(context.Context) error) {
		t.Helper()
		ctx, changed := entstore.TrackCommittedChanges(t.Context())
		if err := call(ctx); err != nil || changed.Load() != want {
			t.Fatalf("follow operation: changed = %v, want %v, error = %v", changed.Load(), want, err)
		}
	}
	var follow TickSubscription
	put := func(ctx context.Context, value TickSubscription) error {
		var err error
		follow, err = s.PutTickSubscription(ctx, "one", value)
		return err
	}
	check(true, func(ctx context.Context) error { return put(ctx, TickSubscription{Target: "https://example.test/"}) })
	check(false, func(ctx context.Context) error {
		return put(ctx, TickSubscription{Target: "https://EXAMPLE.test#fragment"})
	})
	check(false, func(ctx context.Context) error { return put(ctx, follow) })
	check(true, func(ctx context.Context) error {
		return put(ctx, TickSubscription{ID: follow.ID, Target: "Release notes"})
	})
	check(false, func(ctx context.Context) error {
		_, err := s.ListTickSubscriptions(ctx, "one")
		return err
	})
	check(true, func(ctx context.Context) error { return s.DeleteTickSubscription(ctx, "one", follow.ID) })
}

func TestHeartbeatManagedConversationReceipts(t *testing.T) {
	s, resident, at := testAgentTickOwner(t)
	chat, err := s.Create(t.Context(), "one", "Managed chat", false)
	if err != nil {
		t.Fatal(err)
	}
	claim := requireTickClaim(t, s, "heartbeat-manage", at+s.agentTickInterval().Milliseconds())
	manage := s.manageTool(job{account: "one", conversation: resident.ID, turn: claim.input.ID})
	check := func(id string, input manageInput, want bool) {
		t.Helper()
		ctx, changed := entstore.TrackCommittedChanges(t.Context())
		encoded, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		result, err := manage.Run(ctx, model.ToolCall{ID: id, Input: string(encoded)})
		if err != nil || result.IsError || changed.Load() != want {
			t.Fatalf("%s: changed = %v, want %v, result = %+v, error = %v", id, changed.Load(), want, result, err)
		}
	}
	check("inspect", manageInput{Action: "inspect", ID: chat.ID}, false)
	check("idle-stop", manageInput{Action: "stop", ID: chat.ID}, false)
	check("same-title", manageInput{Action: "rename", ID: chat.ID, Title: " Managed chat "}, false)
	check("rename", manageInput{Action: "rename", ID: chat.ID, Title: "Renamed chat"}, true)
	pinned := true
	check("pin", manageInput{Action: "pin", ID: chat.ID, Pinned: &pinned}, true)
	check("pin-again", manageInput{Action: "pin", ID: chat.ID, Pinned: &pinned}, false)
	check("plan", manageInput{Action: "plan_mode", ID: chat.ID, Enabled: &pinned}, true)
	check("plan-again", manageInput{Action: "plan_mode", ID: chat.ID, Enabled: &pinned}, false)
	check("dispatch", manageInput{Action: "send", ID: chat.ID, Text: "Investigate this task."}, true)
	check("dispatch", manageInput{Action: "send", ID: chat.ID, Text: "Investigate this task."}, false)
}

func TestHeartbeatProjectReceipts(t *testing.T) {
	s := testService(t)
	check := func(want bool, call func(context.Context) error) {
		t.Helper()
		ctx, changed := entstore.TrackCommittedChanges(t.Context())
		if err := call(ctx); err != nil || changed.Load() != want {
			t.Fatalf("project operation: changed = %v, want %v, error = %v", changed.Load(), want, err)
		}
	}
	title := "Heartbeat project"
	var project ProjectView
	var sidebar ProjectSidebar
	create := func(ctx context.Context) error {
		var err error
		sidebar, project, err = s.PutProject(ctx, "one", "", nil, ProjectPatch{Title: &title, AutoFolder: true, CreateKey: "repeat-project"})
		return err
	}
	check(true, create)
	check(false, create)
	edit := func(ctx context.Context) error {
		var err error
		sidebar, project, err = s.PutProject(ctx, "one", project.ID, &sidebar.Version, ProjectPatch{Title: &title})
		return err
	}
	check(false, edit)
	title += " updated"
	check(true, edit)
	sort := func(ctx context.Context, name string) error {
		var err error
		sidebar, err = s.ReorderProjectSidebar(ctx, "one", &sidebar.Version, SidebarOrder{ProjectIDs: []string{project.ID}, Sort: name, FromAgent: true})
		return err
	}
	check(false, func(ctx context.Context) error { return sort(ctx, "updated") })
	check(true, func(ctx context.Context) error { return sort(ctx, "manual") })
	check(false, func(ctx context.Context) error { return sort(ctx, "manual") })
}
