package server

import (
	"context"
	"io/fs"
	"log/slog"
	"sync"
	"testing"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	calrpc "clara/internal/selected/calendar/cloud/rpc"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func preferenceRequest[T any](value *T, token string) *connect.Request[T] {
	req := connect.NewRequest(value)
	req.Header().Set("Authorization", "Bearer "+token)
	return req
}

func projectFolderFixture(t *testing.T, db *store.Store, account, path string) *string {
	t.Helper()
	folder, err := db.File.Create().SetAccountID(account).SetPath([]byte(path)).
		SetMode(int64(fs.ModeDir | 0755)).SetModifiedAt(0).Save(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return proto.String(folder.PublicID)
}

func appearanceFixture() *v1.AppearanceSettings {
	profile := &v1.AppearanceProfile{Preset: "clara", Accent: "pink", InterfaceSize: 14, ContentSize: 15, CodeSize: 12, Contrast: 60}
	return &v1.AppearanceSettings{Mode: "dark", Shared: profile, Light: proto.Clone(profile).(*v1.AppearanceProfile), Dark: proto.Clone(profile).(*v1.AppearanceProfile), ReducedMotion: "system", DiffStyle: "color"}
}

func TestAccountLocale(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		app := Server{Context: Context{Auth: auth.Service{DB: database}, Log: slog.Default()}}
		issue := func(account string) string {
			t.Helper()
			token, err := app.Auth.Issue(ctx, account)
			if err != nil {
				t.Fatal(err)
			}
			return token
		}
		owner := seedServerAccount(t, ctx, database, "owner@locale.test", false)
		other := seedServerAccount(t, ctx, database, "other@locale.test", false)
		first, second, separate := issue(owner.ID), issue(owner.ID), issue(other.ID)
		read := func(token string) *v1.Preferences {
			t.Helper()
			result, err := app.endpoints().GetPreferences(ctx, preferenceRequest(&v1.GetPreferencesRequest{}, token))
			if err != nil {
				t.Fatal(err)
			}
			return result.Msg.Preferences
		}
		update := func(token, locale string, version int64) (*connect.Response[v1.UpdateLocaleResponse], error) {
			return app.endpoints().UpdateLocale(ctx, preferenceRequest(&v1.UpdateLocaleRequest{Locale: locale, Version: version}, token))
		}
		if _, err := app.endpoints().UpdateLocale(ctx, connect.NewRequest(&v1.UpdateLocaleRequest{Locale: "en"})); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatalf("unauthenticated update: %v", err)
		}
		if _, err := update(first, "fr", 0); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid locale: %v", err)
		} else {
			requireErrorDetail(t, err, "preferences_invalid")
		}
		if settings := read(first); settings.Locale != "" || settings.LocaleVersion != 0 {
			t.Fatalf("initial settings: %v", settings)
		}

		// Two devices initialize a new account from different browser languages.
		updates := make(chan error, 2)
		for token, locale := range map[string]string{first: "en", second: "zh-CN"} {
			go func() {
				_, err := update(token, locale, 0)
				updates <- err
			}()
		}
		success, conflict := <-updates, <-updates
		if conflict == nil {
			success, conflict = conflict, success
		}
		if success != nil || connect.CodeOf(conflict) != connect.CodeAborted {
			t.Fatalf("concurrent updates: %v, %v", success, conflict)
		}
		requireErrorDetail(t, conflict, "preferences_conflict")
		settings := read(first)
		if settings.LocaleVersion != 1 || (settings.Locale != "en" && settings.Locale != "zh-CN") || !proto.Equal(settings, read(second)) {
			t.Fatalf("locale across devices: %v", settings)
		}
		if _, err := app.endpoints().UpdateTimezone(ctx, preferenceRequest(&v1.UpdateTimezoneRequest{Timezone: "UTC"}, first)); err != nil {
			t.Fatal(err)
		}
		next := "en"
		if settings.Locale == next {
			next = "zh-CN"
		}
		changed, err := update(second, next, settings.LocaleVersion)
		if err != nil {
			t.Fatal(err)
		}
		if got := changed.Msg.Preferences; got.Locale != next || got.LocaleVersion != 2 || got.Timezone != "UTC" || got.TimezoneVersion != 1 || !proto.Equal(got, read(first)) {
			t.Fatalf("updated settings: %v", got)
		}
		if got := read(separate); got.Locale != "" || got.LocaleVersion != 0 {
			t.Fatalf("locale leaked across accounts: %v", got)
		}
		if cleared, err := update(first, "", 2); err != nil || cleared.Msg.Preferences.Locale != "" || cleared.Msg.Preferences.LocaleVersion != 3 {
			t.Fatalf("clearing locale: %v, %v", cleared, err)
		}
	})
}

func TestAccountTimezoneRegistrationAndSettings(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SecretsConfigKey: testutil.SecretsConfigKey}}
		app := Server{Context: Context{Auth: accounts, Log: slog.Default()}}
		register := func(email, timezone string) *v1.RegisterResponse {
			t.Helper()
			result, err := app.endpoints().Register(ctx, connect.NewRequest(&v1.RegisterRequest{
				Email: email, Password: "fixture password", Timezone: timezone,
			}))
			if err != nil {
				t.Fatal(err)
			}
			return result.Msg
		}
		read := func(token string) *v1.Preferences {
			t.Helper()
			result, err := app.endpoints().GetPreferences(ctx, preferenceRequest(&v1.GetPreferencesRequest{}, token))
			if err != nil {
				t.Fatal(err)
			}
			return result.Msg.Preferences
		}
		owner := register("owner@timezone.test", "Asia/Kathmandu")
		if settings := read(owner.Token); settings.Timezone != "Asia/Kathmandu" || settings.TimezoneVersion != 0 {
			t.Fatalf("registered settings = %v", settings)
		}
		other := register("other@timezone.test", "Local")
		if settings := read(other.Token); settings.Timezone != "Asia/Shanghai" || settings.TimezoneVersion != 0 {
			t.Fatalf("invalid registration time zone did not fall back: %v", settings)
		}

		device, err := accounts.Issue(ctx, owner.Account.Id)
		if err != nil {
			t.Fatal(err)
		}
		updatedCalendar, err := calrpc.New(app.endpoints().rpcHost()).UpdateCalendarSettings(ctx, preferenceRequest(&v1.UpdateCalendarSettingsRequest{ShowLunar: true}, owner.Token))
		if err != nil || updatedCalendar.Msg.Timezone != "Asia/Kathmandu" || !updatedCalendar.Msg.ShowLunar || updatedCalendar.Msg.Version != 1 {
			t.Fatalf("lunar update = %v, %v", updatedCalendar, err)
		}

		update := func(zone string, version int64) (*connect.Response[v1.UpdateTimezoneResponse], error) {
			return app.endpoints().UpdateTimezone(ctx, preferenceRequest(&v1.UpdateTimezoneRequest{Timezone: zone, Version: version}, device))
		}
		if _, err := update("America/Los_Angeles", 0); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale settings accepted: %v", err)
		}
		if _, err := update("Local", 1); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid time zone accepted: %v", err)
		}
		updated, err := update("America/Los_Angeles", 1)
		if err != nil || updated.Msg.Preferences.Timezone != "America/Los_Angeles" || updated.Msg.Preferences.TimezoneVersion != 2 {
			t.Fatalf("time zone update = %v, %v", updated, err)
		}
		result, err := calrpc.New(app.endpoints().rpcHost()).GetCalendarSettings(ctx, preferenceRequest(&v1.GetCalendarSettingsRequest{}, owner.Token))
		if err != nil || result.Msg.Timezone != "America/Los_Angeles" || !result.Msg.ShowLunar || result.Msg.Version != 2 {
			t.Fatalf("calendar after time zone update = %v, %v", result, err)
		}
		if settings := read(owner.Token); settings.Timezone != "America/Los_Angeles" || settings.TimezoneVersion != 2 {
			t.Fatalf("time zone on second session = %v", settings)
		}
		updatedCalendar, err = calrpc.New(app.endpoints().rpcHost()).UpdateCalendarSettings(ctx,
			preferenceRequest(&v1.UpdateCalendarSettingsRequest{Timezone: "UTC", Version: 2, ShowLunar: true}, owner.Token))
		if err != nil || updatedCalendar.Msg.Timezone != "UTC" || updatedCalendar.Msg.Version != 3 {
			t.Fatalf("legacy calendar update = %v, %v", updatedCalendar, err)
		}
		if settings := read(device); settings.Timezone != "UTC" || settings.TimezoneVersion != 3 {
			t.Fatalf("time zone after legacy calendar update = %v", settings)
		}
		if settings := read(other.Token); settings.Timezone != "Asia/Shanghai" || settings.TimezoneVersion != 0 {
			t.Fatalf("time zone leaked across accounts = %v", settings)
		}
	})
}

func TestPreferencesIsolationVersionsAndSidebar(t *testing.T) {
	forEachServerDatabase(t, checkPreferencesIsolationVersionsAndSidebar)
}

func checkPreferencesIsolationVersionsAndSidebar(t *testing.T, database *store.Store) {
	ctx := context.Background()
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
	owner := seedServerAccount(t, ctx, database, "owner@preferences.test", false)
	other := seedServerAccount(t, ctx, database, "other@preferences.test", false)
	token, err := accounts.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, err := accounts.Issue(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
	initial, err := app.endpoints().GetPreferences(ctx, preferenceRequest(&v1.GetPreferencesRequest{}, token))
	if err != nil {
		t.Fatal(err)
	}
	if initial.Msg.Preferences.Appearance != nil || initial.Msg.Preferences.AppearanceVersion != 0 {
		t.Fatal("unexpected initial preference")
	}
	saved, err := app.endpoints().UpdateAppearance(ctx, preferenceRequest(&v1.UpdateAppearanceRequest{Appearance: appearanceFixture()}, token))
	if err != nil {
		t.Fatal(err)
	}
	if saved.Msg.Preferences.AppearanceVersion != 1 {
		t.Fatal("version did not advance")
	}
	_, err = app.endpoints().UpdateAppearance(ctx, preferenceRequest(&v1.UpdateAppearanceRequest{Appearance: appearanceFixture()}, token))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale appearance accepted: %v", err)
	}
	invalid := appearanceFixture()
	invalid.Shared.ContentSize = 500
	_, err = app.endpoints().UpdateAppearance(ctx, preferenceRequest(&v1.UpdateAppearanceRequest{Appearance: invalid, Version: 1}, token))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("invalid size accepted: %v", err)
	}
	sidebar, err := app.endpoints().UpdateSidebarSettings(ctx, preferenceRequest(&v1.UpdateSidebarSettingsRequest{Sidebar: &v1.SidebarSettings{Sort: "manual", ShowGroups: true}}, token))
	if err != nil {
		t.Fatal(err)
	}
	if sidebar.Msg.Preferences.AppearanceVersion != 1 || sidebar.Msg.Preferences.SidebarVersion != 1 || !proto.Equal(sidebar.Msg.Preferences.Appearance, appearanceFixture()) {
		t.Fatal("sidebar save overwrote appearance")
	}
	isolated, err := app.endpoints().GetPreferences(ctx, preferenceRequest(&v1.GetPreferencesRequest{}, otherToken))
	if err != nil {
		t.Fatal(err)
	}
	if isolated.Msg.Preferences.Appearance != nil || isolated.Msg.Preferences.Sidebar != nil {
		t.Fatal("preferences leaked across accounts")
	}

	chat, err := agents.Conversations.Create(ctx, owner.ID, "\u804a\u5929", false)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := agents.Conversations.Create(ctx, other.ID, "\u5176\u4ed6\u8d26\u53f7", false)
	if err != nil {
		t.Fatal(err)
	}
	request := func(folder *string) (*connect.Response[v1.PutSidebarGroupResponse], error) {
		return app.endpoints().PutSidebarGroup(ctx, preferenceRequest(&v1.PutSidebarGroupRequest{
			Group: &v1.SidebarGroup{Title: " \u5de5\u4f5c ", FolderEntryId: folder},
		}, token))
	}
	if _, err := request(nil); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("missing project folder accepted: %v", err)
	}
	foreignFolder := projectFolderFixture(t, database, other.ID, "/foreign-project")
	if _, err := request(foreignFolder); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("foreign project folder accepted: %v", err)
	}
	folder := projectFolderFixture(t, database, owner.ID, "/project")
	created, err := request(folder)
	if err != nil {
		t.Fatal(err)
	}
	group := created.Msg.Sidebar.Groups[0]
	if group.Title != "\u5de5\u4f5c" || created.Msg.Sidebar.Version != 1 || group.GetIcon() != "folder" ||
		group.GetFolderEntryId() != *folder || group.GetFolderPath() != "/project" {
		t.Fatal("invalid group")
	}
	_, err = app.endpoints().MoveSidebarConversation(ctx, preferenceRequest(&v1.MoveSidebarConversationRequest{Id: foreign.ID, GroupId: group.Id, Version: 1}, token))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign conversation moved: %v", err)
	}
	_, err = app.endpoints().MoveSidebarConversation(ctx, preferenceRequest(&v1.MoveSidebarConversationRequest{
		Id: chat.ID, GroupId: group.Id, Version: 1, ConversationIds: []string{chat.ID, foreign.ID},
	}, token))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("atomic move accepted a foreign reorder: %v", err)
	}
	unchanged, err := agents.Conversations.Get(ctx, owner.ID, chat.ID)
	if err != nil || unchanged.GroupID != "" || unchanged.ManualOrder != chat.ManualOrder {
		t.Fatalf("failed reorder left a partial move: %+v, %v", unchanged, err)
	}
	moved, err := app.endpoints().MoveSidebarConversation(ctx, preferenceRequest(&v1.MoveSidebarConversationRequest{
		Id: chat.ID, GroupId: group.Id, Version: 1, ConversationIds: []string{chat.ID},
	}, token))
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.endpoints().MoveSidebarConversation(ctx, preferenceRequest(&v1.MoveSidebarConversationRequest{Id: foreign.ID, GroupId: group.Id}, otherToken))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign group accepted: %v", err)
	}
	_, err = app.endpoints().ReorderSidebar(ctx, preferenceRequest(&v1.ReorderSidebarRequest{ConversationIds: []string{chat.ID, foreign.ID}, Version: moved.Msg.Sidebar.Version}, token))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign reorder accepted: %v", err)
	}
	state, err := app.endpoints().GetSidebar(ctx, preferenceRequest(&v1.GetSidebarRequest{}, token))
	if err != nil {
		t.Fatal(err)
	}
	if state.Msg.Sidebar.Version != moved.Msg.Sidebar.Version {
		t.Fatal("failed reorder incremented version")
	}
	edited, err := app.endpoints().PutSidebarGroup(ctx, preferenceRequest(&v1.PutSidebarGroupRequest{
		Version: state.Msg.Sidebar.Version, Group: &v1.SidebarGroup{
			Id: group.Id, Title: group.Title, Icon: proto.String("code"), Color: proto.String("#a47cf1"),
			Pinned: proto.Bool(true),
		},
	}, token))
	if err != nil {
		t.Fatal(err)
	}
	group = edited.Msg.Sidebar.Groups[0]
	if group.GetIcon() != "code" || group.GetColor() != "#a47cf1" ||
		!group.GetPinned() || group.GetFolderEntryId() != *folder {
		t.Fatalf("project metadata did not persist: %v", group)
	}
	list, err := app.endpoints().ListConversations(ctx, preferenceRequest(&v1.ListConversationsRequest{}, token))
	if err != nil {
		t.Fatal(err)
	}
	if list.Msg.Conversations[0].UpdatedAt != chat.UpdatedAt || list.Msg.Conversations[0].GroupId != group.Id {
		t.Fatal("moving changed activity time or lost group")
	}
	_, err = app.endpoints().UpdateConversation(ctx, preferenceRequest(&v1.UpdateConversationRequest{Id: chat.ID, Archived: proto.Bool(true)}, token))
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.endpoints().DeleteSidebarGroup(ctx, preferenceRequest(&v1.DeleteSidebarGroupRequest{Id: group.Id, Version: edited.Msg.Sidebar.Version}, token))
	if err != nil {
		t.Fatal(err)
	}
	list, err = app.endpoints().ListConversations(ctx, preferenceRequest(&v1.ListConversationsRequest{}, token))
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Msg.Conversations) != 1 || list.Msg.Conversations[0].GroupId != "" || !list.Msg.Conversations[0].Archived {
		t.Fatal("deleting group lost archived conversation")
	}

	var wg sync.WaitGroup
	codes := make(chan connect.Code, 2)
	for range 2 {
		wg.Go(func() {
			_, err := app.endpoints().UpdateAppearance(ctx, preferenceRequest(&v1.UpdateAppearanceRequest{Appearance: appearanceFixture(), Version: 1}, token))
			if err == nil {
				codes <- 0
			} else {
				codes <- connect.CodeOf(err)
			}
		})
	}
	wg.Wait()
	close(codes)
	failures := 0
	for code := range codes {
		if code == connect.CodeAborted {
			failures++
		} else if code != connect.Code(0) {
			t.Fatalf("unexpected concurrent error: %v", code)
		}
	}
	if failures != 1 {
		t.Fatalf("concurrent saves did not conflict: %d", failures)
	}
}
