package agentfs

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"testing"

	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/testutil/sharefixture"
)

func TestSkillWorkspaceAndLiveSharing(t *testing.T) {
	store, _ := workspaceStore(t)
	ctx := t.Context()
	owner := Namespace{Store: store, Account: "one"}
	recipient := Namespace{Store: store, Account: "two"}
	packRoot := MountRoot + "/writing"
	manifest := packRoot + "/brief/SKILL.md"
	folder, err := store.CreateLibraryNode(ctx, owner.Account, "folder", "writing", "root")
	if err != nil {
		t.Fatal(err)
	}
	const source = "---\ntype: skill\ntitle: brief\n---\nv1"
	if _, err = store.CreateSkill(ctx, owner.Account, folder.ID, "brief", []byte(source)); err != nil {
		t.Fatal(err)
	}
	if err = owner.Write(ctx, packRoot+"/nested/brief/SKILL.md", []byte("ordinary"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	pack, err := owner.Stat(ctx, packRoot)
	if err != nil {
		t.Fatal(err)
	}
	shared := path.Join(SharedRoot, pack.ID)
	skillDir, err := owner.Stat(ctx, path.Dir(manifest))
	if err != nil || skillDir.ID == "" {
		t.Fatalf("skill directory = %+v, %v", skillDir, err)
	}
	sharedManifest := path.Join(shared, "brief", "SKILL.md")
	link := sharefixture.Create(t, ctx, store, "one", sharing.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
	discover := func(account, root string) []string {
		t.Helper()
		space := Namespace{Store: store, Account: account}
		catalog, err := space.SkillPreview(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		var result []string
		for _, hit := range catalog.Hits {
			if hit.ID != skillDir.ID || hit.Name != "brief" {
				t.Fatalf("unexpected skill: %+v", hit)
			}
			result = append(result, path.Join(hit.Path, "SKILL.md"))
		}
		return result
	}
	if got := discover("one", MountRoot); !slices.Equal(got, []string{manifest}) {
		t.Fatalf("owned skill catalog = %+v", got)
	}
	if got := discover("two", SharedRoot); len(got) != 0 {
		t.Fatalf("pending share discovered: %+v", got)
	}
	sharefixture.Accept(t, ctx, store, "two", link)
	if got := discover("two", SharedRoot); !slices.Equal(got, []string{sharedManifest}) {
		t.Fatalf("shared skill catalog = %+v", got)
	}
	matches, err := recipient.search(ctx, SharedRoot, "brief", "", "", 12)
	if err != nil || !slices.ContainsFunc(matches.Hits, func(hit blob.SearchHit) bool {
		return hit.Entry.Path == sharedManifest
	}) {
		t.Fatalf("shared skill search = %+v, %v", matches, err)
	}
	if err := recipient.Write(ctx, sharedManifest, []byte("v2"), 0600, false, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("viewer write = %v", err)
	}
	if _, err := store.UpdateMember(ctx, "one", pack.ID, "two", blob.ShareEditor); err != nil {
		t.Fatal(err)
	}
	if err := recipient.Write(ctx, sharedManifest, []byte("v2"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if body, err := owner.Read(ctx, manifest); err != nil || string(body) != "v2" {
		t.Fatalf("owner sees %q, %v", body, err)
	}
	if err := recipient.Remove(ctx, shared, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("editor removed share root through workspace: %v", err)
	}
	if err := store.RemoveMember(ctx, "one", pack.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if got := discover("two", SharedRoot); len(got) != 0 {
		t.Fatalf("revoked share discovered: %+v", got)
	}
	if _, err := recipient.Read(ctx, sharedManifest); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("revoked share read = %v", err)
	}
	if matches, err := recipient.search(ctx, SharedRoot, "brief", "", "", 12); err != nil || len(matches.Hits) != 0 {
		t.Fatalf("revoked skill search = %+v, %v", matches, err)
	}
}

func TestSkillPreviewContinuesFromProject(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	space := Namespace{Store: store, Account: "one"}
	const source = "---\ntype: skill\n---\nBody"
	for i := range 101 {
		if i == 100 {
			page, err := space.SkillPreview(ctx, MountRoot)
			if err != nil || len(page.Hits) != i || page.NextCursor != "" {
				t.Fatalf("exact page size has %d hits, cursor %q, err %v", len(page.Hits), page.NextCursor, err)
			}
		}
		name := fmt.Sprintf("/mnt/outside/s%03d/SKILL.md", i)
		if err := space.Write(ctx, name, []byte(source), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	page, err := space.SkillPreview(ctx, MountRoot)
	if err != nil || len(page.Hits) != 100 || page.NextCursor == "" {
		t.Fatalf("partial page has %d hits, cursor %q, err %v", len(page.Hits), page.NextCursor, err)
	}
	project := Files{Store: store, Account: "one", LocalRoot: "/project", WorkspaceOptions: WorkspaceOptions{ProjectID: "project"}}
	hits, cursor := searchToolPage(t, project, searchInput{Path: "local:///mnt", Type: "skill", Cursor: page.NextCursor})
	if len(hits) != 1 || hits[0].Path != "local:///mnt/outside/s100" || cursor != "" {
		t.Fatalf("project continuation: %+v, %q", hits, cursor)
	}
	const outside = MountRoot + "/outside/s100/SKILL.md"
	if _, err := project.namespace().Read(ctx, outside); err != nil {
		t.Fatal(err)
	}
	if err := project.namespace().Write(ctx, outside, []byte("rewrite"), 0600, false, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("project wrote outside folder: %v", err)
	}
}
