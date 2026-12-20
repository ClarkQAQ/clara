package agent

import (
	"encoding/json"
	"errors"
	"testing"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/accountpreference"
	"clara/internal/db/ent/file"
)

func TestProjectSidebarCreateRetryAndDelete(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	initial, err := ReadProjectSidebar(ctx, s.DB.Client, "one")
	if err != nil || initial.Version != 0 || initial.Projects == nil || len(initial.Projects) != 0 {
		t.Fatalf("initial sidebar = %+v, %v", initial, err)
	}
	title := " \u7814\u7a76 "
	created, project, err := s.PutProject(ctx, "one", "", &initial.Version, ProjectPatch{Title: &title, AutoFolder: true, CreateKey: "call-one"})
	if err != nil || project.Title != "\u7814\u7a76" || project.FolderEntryID == "" || project.FolderPath == "" || created.Version != 1 {
		t.Fatalf("created project = %+v, version %d, %v", project, created.Version, err)
	}
	replayed, same, err := s.PutProject(ctx, "one", "", &initial.Version, ProjectPatch{Title: &title, AutoFolder: true, CreateKey: "call-one"})
	if err != nil || replayed.Version != created.Version || len(replayed.Projects) != 1 || same.ID != project.ID || same.FolderEntryID != project.FolderEntryID {
		t.Fatalf("replayed creation = %+v, %+v, %v", replayed, same, err)
	}
	countTest(t, 1, s.DB.File.Query().Where(file.AccountIDEQ("one"), file.NamespaceEQ(string(blob.Space))))
	if _, _, err := s.PutProject(ctx, "two", project.ID, nil, ProjectPatch{Title: &title}); !ent.IsNotFound(err) {
		t.Fatalf("foreign project edit: %v", err)
	}
	if _, _, err := s.PutProject(ctx, "one", project.ID, &initial.Version, ProjectPatch{Title: &title}); !errors.Is(err, ErrSidebarConflict) {
		t.Fatalf("stale project edit: %v", err)
	}
	if _, _, err := s.PutProject(ctx, "two", "", nil, ProjectPatch{Title: &title, FolderEntryID: &project.FolderEntryID}); !errors.Is(err, blob.ErrProjectFolderRequired) {
		t.Fatalf("foreign project folder: %v", err)
	}
	chat, err := s.CreateInProject(ctx, "one", "\u4fdd\u7559", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	archived := true
	if _, err := s.Update(ctx, "one", chat.ID, nil, &archived, nil, true); err != nil {
		t.Fatal(err)
	}
	name, err := blob.ProjectInstructionsFile(ctx, s.DB.Client, "one", project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Write(ctx, "one", name, []byte("\u9879\u76ee\u89c4\u5219"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.DeleteProject(ctx, "one", project.ID, &created.Version)
	if err != nil || len(deleted.Projects) != 0 || deleted.Version != 2 {
		t.Fatalf("deleted sidebar = %+v, %v", deleted, err)
	}
	chat, err = s.Get(ctx, "one", chat.ID)
	if err != nil || !chat.Archived || chat.GroupID != "" {
		t.Fatalf("retained chat = %+v, %v", chat, err)
	}
	folder, err := s.Blobs.Stat(ctx, "one", project.FolderPath)
	if err != nil || folder.ID != project.FolderEntryID {
		t.Fatalf("retained folder = %+v, %v", folder, err)
	}
	countTest(t, 1, s.DB.File.Query().Where(file.AccountIDEQ("one"), file.NamespaceEQ(string(blob.Space)), file.PathEQ([]byte(name))))
}

func TestAgentProjectSidebarReorderSynchronizesSort(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	first := ordinaryTest(t, s)
	second := ordinaryTest(t, s)
	project := testProject(t, s, "project")
	version := int64(0)
	invalidOrders := []SidebarOrder{
		{ProjectIDs: []string{}, FromAgent: true},
		{ConversationIDs: []string{first.ID}, FromAgent: true},
		{ConversationIDs: []string{first.ID, first.ID}, FromAgent: true},
	}
	for _, order := range invalidOrders {
		if _, err := s.ReorderProjectSidebar(ctx, "one", &version, order); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid reorder %+v: %v", order, err)
		}
	}
	order := SidebarOrder{ProjectIDs: []string{project.ID}, ConversationIDs: []string{second.ID, first.ID}, FromAgent: true}
	if _, err := s.ReorderProjectSidebar(ctx, "one", nil, order); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unversioned reorder: %v", err)
	}
	result, err := s.ReorderProjectSidebar(ctx, "one", &version, order)
	if err != nil || result.Version != 1 {
		t.Fatalf("reorder = %+v, %v", result, err)
	}
	if _, err := s.ReorderProjectSidebar(ctx, "one", &version, order); !errors.Is(err, ErrSidebarConflict) {
		t.Fatalf("stale reorder: %v", err)
	}
	for i, id := range order.ConversationIDs {
		chat, err := s.Get(ctx, "one", id)
		if err != nil || chat.ManualOrder != int64(i) {
			t.Fatalf("chat %s order = %+v, %v", id, chat, err)
		}
	}
	assertProjectSidebarSort(t, s, 1, "manual")
	if _, err := s.ReorderProjectSidebar(ctx, "one", &result.Version, SidebarOrder{Sort: "updated", FromAgent: true}); err != nil {
		t.Fatal(err)
	}
	assertProjectSidebarSort(t, s, 2, "updated")
}

func TestAgentMoveProjectConversationValidatesOrderAndUpdatesSort(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	other := ordinaryTest(t, s)
	project := testProject(t, s, "target")
	version := int64(0)
	partial := SidebarOrder{ConversationIDs: []string{chat.ID}, FromAgent: true}
	if _, err := s.MoveProjectConversation(ctx, "one", chat.ID, project.ID, &version, partial); !errors.Is(err, ErrInvalid) {
		t.Fatalf("partial move order: %v", err)
	}
	unchanged, err := s.Get(ctx, "one", chat.ID)
	if err != nil || unchanged.GroupID != "" || unchanged.ManualOrder != chat.ManualOrder {
		t.Fatalf("partial order changed conversation: %+v, %v", unchanged, err)
	}
	sidebar, err := ReadProjectSidebar(ctx, s.DB.Client, "one")
	if err != nil || sidebar.Version != version {
		t.Fatalf("partial order changed sidebar version: %+v, %v", sidebar, err)
	}
	countTest(t, 0, s.DB.AccountPreference.Query().Where(accountpreference.AccountIDEQ("one"), accountpreference.SidebarNotNil()))

	order := SidebarOrder{ConversationIDs: []string{other.ID, chat.ID}, FromAgent: true}
	if _, err := s.MoveProjectConversation(ctx, "one", chat.ID, project.ID, nil, order); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unversioned move order: %v", err)
	}
	result, err := s.MoveProjectConversation(ctx, "one", chat.ID, project.ID, &version, order)
	if err != nil || result.Version != version+1 {
		t.Fatalf("move with order = %+v, %v", result, err)
	}
	moved, err := s.Get(ctx, "one", chat.ID)
	if err != nil || moved.GroupID != project.ID || moved.ManualOrder != 1 {
		t.Fatalf("moved conversation = %+v, %v", moved, err)
	}
	other, err = s.Get(ctx, "one", other.ID)
	if err != nil || other.GroupID != "" || other.ManualOrder != 0 {
		t.Fatalf("other conversation = %+v, %v", other, err)
	}
	assertProjectSidebarSort(t, s, 1, "manual")
}

func assertProjectSidebarSort(t *testing.T, s *Service, version int64, sort string) {
	t.Helper()
	row, err := s.DB.AccountPreference.Query().Where(accountpreference.AccountIDEQ("one")).Only(t.Context())
	if err != nil || row.SidebarVersion != version {
		t.Fatalf("stored settings = %+v, %v", row, err)
	}
	var settings struct {
		Sort                                                       string
		ShowPinned, ShowGroups, ShowEmptyGroups, ManualInitialized bool
	}
	if err := json.Unmarshal(row.Sidebar, &settings); err != nil || settings.Sort != sort ||
		!settings.ShowPinned || !settings.ShowGroups || !settings.ShowEmptyGroups || !settings.ManualInitialized {
		t.Fatalf("sidebar settings = %s, %v", row.Sidebar, err)
	}
}
