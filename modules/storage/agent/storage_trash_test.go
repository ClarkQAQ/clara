package library_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/agent"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func trashTools(t *testing.T, s *agent.Service, j turn.Job) (tool.Tool, tool.Tool) {
	t.Helper()
	tools, _ := s.Tools.Assemble(j)
	return agenttest.KnowledgeFixtureTool(t, tools, "clara__library__list_trash"),
		agenttest.KnowledgeFixtureTool(t, tools, "clara__library__restore_trash")
}

func callTrash(t *testing.T, item tool.Tool, args map[string]string, wantError string) string {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	result, err := item.Run(t.Context(), model.ToolCall{Name: item.Info().Name, Input: string(raw)})
	if err != nil || result.IsError != (wantError != "") || !strings.Contains(result.Content, wantError) {
		t.Fatalf("%s(%s) = %+v, %v, want error %q", item.Info().Name, raw, result, err, wantError)
	}
	return result.Content
}

func trashPage(t *testing.T, list tool.Tool, cursor string) library.StorageTrashPage {
	t.Helper()
	args := map[string]string{}
	if cursor != "" {
		args["cursor"], args["path"] = cursor, "local:///mnt"
	}
	body := callTrash(t, list, args, "")
	var page library.StorageTrashPage
	if err := json.Unmarshal([]byte(body), &page); err != nil || page.Items == nil {
		t.Fatalf("listing cursor %q = %s, %v", cursor, body, err)
	}
	return page
}

func TestLibraryTrashPaginationAndRetry(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	list, restore := trashTools(t, s, turn.Job{Identity: turn.Identity{Account: "one", Kind: "ordinary"}})
	want := make(map[string]bool)
	for i := range 13 {
		name := fmt.Sprintf("/report-%02d.txt", i)
		if err := s.Blobs.Write(ctx, "one", name, []byte(name), 0600, false, false); err != nil {
			t.Fatal(err)
		}
		if err := s.Blobs.Remove(ctx, "one", name, false); err != nil {
			t.Fatal(err)
		}
		want["local:///mnt"+name] = true
	}
	// A timestamp tie forces pagination to use the entry ID as well.
	if err := s.DB.TrashItem.Update().SetDeletedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	first := trashPage(t, list, "")
	if len(first.Items) != 12 || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	boundary := first.Items[len(first.Items)-1]
	callTrash(t, list, map[string]string{"cursor": boundary.ID}, fs.ErrInvalid.Error())
	last := trashPage(t, list, first.NextCursor)
	if len(last.Items) != 1 || last.NextCursor != "" {
		t.Fatalf("last page = %+v", last)
	}
	seen := make(map[string]bool)
	for _, item := range slices.Concat(first.Items, last.Items) {
		if !strings.HasPrefix(item.ID, "file:") || item.Kind != "file" || item.DeletedAt <= 0 || !want[item.Name] || seen[item.ID] {
			t.Fatalf("unexpected trash entry = %+v", item)
		}
		seen[item.ID] = true
		delete(want, item.Name)
	}
	id := map[string]string{"id": boundary.ID}
	callTrash(t, restore, id, "")
	callTrash(t, restore, id, fs.ErrNotExist.Error())
	path := strings.TrimPrefix(boundary.Name, "local:///mnt")
	if data, err := s.Blobs.Read(ctx, "one", path); err != nil || string(data) != path {
		t.Fatalf("restored file = %q, %v", data, err)
	}
	if retry := trashPage(t, list, first.NextCursor); !slices.Equal(retry.Items, last.Items) || retry.NextCursor != "" {
		t.Fatalf("retry after restoring cursor entry = %+v", retry)
	}
	if remaining := trashPage(t, list, ""); len(remaining.Items) != 12 || remaining.NextCursor != "" {
		t.Fatalf("exactly one page left = %+v", remaining)
	}
}

func TestLibraryTrashPermissionsAndRestoreConflict(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	const dir = "/report #1"
	const file = dir + "/notes.txt"
	if err := s.Blobs.Write(ctx, "one", file, []byte("original"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Remove(ctx, "one", dir, true); err != nil {
		t.Fatal(err)
	}
	list, restore := trashTools(t, s, turn.Job{Identity: turn.Identity{Account: "one", Kind: "ordinary"}})
	page := trashPage(t, list, "")
	if len(page.Items) != 1 || page.Items[0].Kind != "directory" || page.Items[0].Name != "local:///mnt/report%20%231" {
		t.Fatalf("directory listing = %+v", page)
	}
	id := map[string]string{"id": page.Items[0].ID}
	callTrash(t, list, map[string]string{"path": "ssh://host/mnt"}, "local:///mnt")
	callTrash(t, restore, map[string]string{"id": strings.TrimPrefix(id["id"], "file:")}, "file:<id>")

	otherList, otherRestore := trashTools(t, s, turn.Job{Identity: turn.Identity{Account: "two", Kind: "ordinary"}})
	if other := trashPage(t, otherList, ""); len(other.Items) != 0 || other.NextCursor != "" {
		t.Fatalf("another account saw trash = %+v", other)
	}
	callTrash(t, otherRestore, id, fs.ErrNotExist.Error())
	group := agenttest.TestProject(t, s, "restricted")
	project, err := turn.ReadProject(ctx, s.DB.Client, "one", group.ID)
	if err != nil {
		t.Fatal(err)
	}
	projectList, projectRestore := trashTools(t, s, turn.Job{Identity: turn.Identity{Account: "one", Kind: "ordinary"}, Resources: turn.Resources{Project: project}})
	callTrash(t, projectList, map[string]string{}, fs.ErrPermission.Error())
	callTrash(t, projectRestore, id, fs.ErrPermission.Error())

	if err := s.Blobs.Write(ctx, "one", dir, []byte("replacement"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	callTrash(t, restore, id, fs.ErrExist.Error())
	if data, err := s.Blobs.Read(ctx, "one", dir); err != nil || string(data) != "replacement" {
		t.Fatalf("existing file overwritten = %q, %v", data, err)
	}
	if err := s.Blobs.Rename(ctx, "one", dir, "/replacement"); err != nil {
		t.Fatal(err)
	}
	callTrash(t, restore, id, "")
	if data, err := s.Blobs.Read(ctx, "one", file); err != nil || string(data) != "original" {
		t.Fatalf("restored tree = %q, %v", data, err)
	}
	if remaining := trashPage(t, list, ""); len(remaining.Items) != 0 || remaining.NextCursor != "" {
		t.Fatalf("restored entry still listed = %+v", remaining)
	}
}
