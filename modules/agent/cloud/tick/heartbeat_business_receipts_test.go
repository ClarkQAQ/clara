package tick_test

import (
	"context"
	"encoding/json"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/projects"
	"clara/internal/selected/chat/cloud/subscriptions"
	turnstate "clara/internal/selected/chat/cloud/turn"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/tool/session"
)

func TestHeartbeatFollowReceipts(t *testing.T) {
	s := agenttest.New(t)
	check := func(want bool, call func(context.Context) error) {
		t.Helper()
		ctx, changed := store.TrackCommittedChanges(t.Context())
		if err := call(ctx); err != nil || changed.Load() != want {
			t.Fatalf("follow operation: changed = %v, want %v, error = %v", changed.Load(), want, err)
		}
	}
	var follow subscriptions.TickSubscription
	put := func(ctx context.Context, value subscriptions.TickSubscription) error {
		var err error
		follow, err = s.Subscriptions.PutSubscription(ctx, "one", value)
		return err
	}
	check(true, func(ctx context.Context) error {
		return put(ctx, subscriptions.TickSubscription{Target: "https://example.test/"})
	})
	check(false, func(ctx context.Context) error {
		return put(ctx, subscriptions.TickSubscription{Target: "https://EXAMPLE.test#fragment"})
	})
	check(false, func(ctx context.Context) error { return put(ctx, follow) })
	check(true, func(ctx context.Context) error {
		return put(ctx, subscriptions.TickSubscription{ID: follow.ID, Target: "Release notes"})
	})
	check(false, func(ctx context.Context) error {
		_, err := s.Subscriptions.ListSubscriptions(ctx, "one")
		return err
	})
	check(true, func(ctx context.Context) error { return s.Subscriptions.DeleteSubscription(ctx, "one", follow.ID) })
}

func TestHeartbeatManagedConversationReceipts(t *testing.T) {
	s, resident, at := agenttest.TestAgentTickOwner(t)
	chat, err := s.Conversations.Create(t.Context(), "one", "Managed chat", false)
	if err != nil {
		t.Fatal(err)
	}
	claim := agenttest.RequireTickClaim(t, s, "heartbeat-manage", at+s.Limits().TickInterval.Milliseconds())
	items := s.Tools.Management(turnstate.Job{
		Identity: turnstate.Identity{Kind: "clara", Account: "one", Conversation: resident.ID, Turn: claim.Input.ID},
	})
	check := func(id, op string, input session.Input, want bool) {
		manage := agenttest.KnowledgeFixtureTool(t, items, "clara__session__"+op)
		t.Helper()
		ctx, changed := store.TrackCommittedChanges(t.Context())
		encoded, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		result, err := manage.Run(ctx, model.ToolCall{ID: id, Input: string(encoded)})
		if err != nil || result.IsError || changed.Load() != want {
			t.Fatalf("%s: changed = %v, want %v, result = %+v, error = %v", id, changed.Load(), want, result, err)
		}
	}
	check("inspect", "config", session.Input{ID: chat.ID}, false)
	check("idle-stop", "stop", session.Input{ID: chat.ID}, false)
	check("same-title", "configure", session.Input{ID: chat.ID, Title: " Managed chat "}, false)
	check("rename", "configure", session.Input{ID: chat.ID, Title: "Renamed chat"}, true)
	pinned := true
	check("pin", "configure", session.Input{ID: chat.ID, Pinned: &pinned}, true)
	check("pin-again", "configure", session.Input{ID: chat.ID, Pinned: &pinned}, false)
	check("plan", "configure", session.Input{ID: chat.ID, PlanMode: &pinned}, true)
	check("plan-again", "configure", session.Input{ID: chat.ID, PlanMode: &pinned}, false)
	check("dispatch", "send", session.Input{ID: chat.ID, Text: "Investigate this task."}, true)
	check("dispatch", "send", session.Input{ID: chat.ID, Text: "Investigate this task."}, false)
}

func TestHeartbeatProjectReceipts(t *testing.T) {
	s := agenttest.New(t)
	check := func(want bool, call func(context.Context) error) {
		t.Helper()
		ctx, changed := store.TrackCommittedChanges(t.Context())
		if err := call(ctx); err != nil || changed.Load() != want {
			t.Fatalf("project operation: changed = %v, want %v, error = %v", changed.Load(), want, err)
		}
	}
	title := "Heartbeat project"
	var project projects.ProjectView
	var sidebar projects.ProjectSidebar
	create := func(ctx context.Context) error {
		var err error
		sidebar, project, err = s.Projects.Put(ctx, "one", "", nil, projects.ProjectPatch{Title: &title, AutoFolder: true, CreateKey: "repeat-project"})
		return err
	}
	check(true, create)
	check(false, create)
	edit := func(ctx context.Context) error {
		var err error
		sidebar, project, err = s.Projects.Put(ctx, "one", project.ID, &sidebar.Version, projects.ProjectPatch{Title: &title})
		return err
	}
	check(false, edit)
	title += " updated"
	check(true, edit)
	sort := func(ctx context.Context, name string) error {
		var err error
		sidebar, err = s.Projects.ReorderSidebar(ctx, "one", &sidebar.Version, projects.SidebarOrder{ProjectIDs: []string{project.ID}, Sort: name, FromAgent: true})
		return err
	}
	check(false, func(ctx context.Context) error { return sort(ctx, "updated") })
	check(true, func(ctx context.Context) error { return sort(ctx, "manual") })
	check(false, func(ctx context.Context) error { return sort(ctx, "manual") })
}
