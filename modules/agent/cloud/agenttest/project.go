package agenttest

import (
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/storage/cloud"
)

func TestProject(t *testing.T, s *agent.Service, project string) *ent.SidebarGroup {
	t.Helper()
	ctx := t.Context()
	root := "/project-" + project
	if err := s.Blobs.Mkdir(ctx, "one", root, 0755, false); err != nil {
		t.Fatal(err)
	}
	folder, err := s.Blobs.Stat(ctx, "one", root)
	if err != nil {
		t.Fatal(err)
	}
	folderID, err := blob.ResolveFileID(ctx, s.DB.Client, folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.DB.SidebarGroup.Create().SetID(project).SetAccountID("one").
		SetTitle(project).SetPosition(0).SetWorkspaceFolderID(folderID).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Write(ctx, "one", root+"/AGENTS.md", []byte("project-instruction-fixture"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	return result
}
