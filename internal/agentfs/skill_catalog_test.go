package agentfs

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"testing"

	"clara/internal/blob"
)

func TestSkillPackWorkspaceAndLiveSharing(t *testing.T) {
	store, _ := workspaceStore(t)
	ctx := t.Context()
	owner := Namespace{Store: store, Account: "one"}
	recipient := Namespace{Store: store, Account: "two"}
	packRoot := SkillPacksRoot + "/writing"
	manifest := packRoot + "/brief/SKILL.md"
	if err := owner.Write(ctx, manifest, []byte("v1"), 0600, true, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("write to undeclared pack = %v", err)
	}
	if err := store.Scope(blob.SkillPacks).Mkdir(ctx, owner.Account, "/writing", 0755, false); err != nil {
		t.Fatal(err)
	}
	if err := owner.Write(ctx, manifest, []byte("v1"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := owner.Write(ctx, SkillsRoot+"/writing/brief/SKILL.md", []byte("nested"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := owner.Write(ctx, SkillsRoot+"/brief/SKILL.md", []byte("standalone"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := owner.Remove(ctx, packRoot, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("owner removed pack root through workspace: %v", err)
	}
	if err := owner.Rename(ctx, packRoot, SkillPacksRoot+"/moved"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("owner moved pack root through workspace: %v", err)
	}
	pack, err := owner.Stat(ctx, packRoot)
	if err != nil {
		t.Fatal(err)
	}
	shared := path.Join(SharedRoot, pack.ID)
	sharedManifest := path.Join(shared, "brief", "SKILL.md")
	if _, err := store.InviteMember(ctx, "one", pack.ID, "two@test.local", blob.ShareViewer); err != nil {
		t.Fatal(err)
	}
	discover := func(account string) []SkillManifest {
		t.Helper()
		var result []SkillManifest
		if err := DiscoverSkills(ctx, store, account, func(skill SkillManifest) error {
			result = append(result, skill)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := discover("one"); !slices.Equal(got, []SkillManifest{
		{Name: "brief", Path: SkillsRoot + "/brief/SKILL.md", Size: 10},
		{Name: "brief", Path: manifest, PackName: "writing", Size: 2},
	}) {
		t.Fatalf("owned skill catalog = %+v", got)
	}
	if got := discover("two"); len(got) != 0 {
		t.Fatalf("pending share discovered: %+v", got)
	}
	if err := store.RespondToInvite(ctx, "two", pack.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := discover("two"); !slices.Equal(got, []SkillManifest{
		{Name: "brief", Path: sharedManifest, PackName: "writing", Size: 2, Shared: true},
	}) {
		t.Fatalf("shared skill catalog = %+v", got)
	}
	matches, err := recipient.search(ctx, SharedRoot, "brief", "", 12)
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
	if got := discover("two"); len(got) != 0 {
		t.Fatalf("revoked share discovered: %+v", got)
	}
	if _, err := recipient.Read(ctx, sharedManifest); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("revoked share read = %v", err)
	}
	if matches, err := recipient.search(ctx, SharedRoot, "brief", "", 12); err != nil || len(matches.Hits) != 0 {
		t.Fatalf("revoked skill search = %+v, %v", matches, err)
	}
}
