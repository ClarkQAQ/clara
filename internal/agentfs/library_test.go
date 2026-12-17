package agentfs

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"strings"
	"testing"

	"clara/internal/blob"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/tool"
)

func TestLibraryDestinations(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	files := Files{Store: store, Account: "one", Cwd: "local:///mnt/space/Projects", RemoteAllowed: true}
	tools := files.Tools()
	if err := store.Mkdir(ctx, "one", "/Projects", 0755, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Mkdir(ctx, "one", "/tmp", 0755, false); err != nil {
		t.Fatal(err)
	}
	makePack := tools.Mkdir()
	write := tools.Write()
	copyFile := tools.Copy()
	for _, test := range []struct {
		command          tool.Tool
		kind, dest, hint string
	}{
		{makePack, "skill_pack", "/tmp/writing", "/mnt/skill-packs"},
		{makePack, "skill_pack", "local:///tmp/writing", "/mnt/skill-packs"},
		{makePack, "skill_pack", "../../../tmp/writing", "/mnt/skill-packs"},
		{makePack, "skill_pack", ".", "name"},
		{makePack, "skill_pack", "local:///mnt/space/Projects/foo/%2e%2e", "name"},
		{makePack, "skill_pack", "sftp://dev/mnt/space/writing", "local"},
		{makePack, "skill_pack", "/mnt/account/writing", "/mnt/space"},
		{makePack, "skill_pack", "/mnt/sticker-packs/writing", "/mnt/skill-packs"},
		{makePack, "sticker_pack", "/mnt/files/photos", "/mnt/sticker-packs"},
		{makePack, "sticker_pack", "/mnt/space/missing/photos", "mkdir"},
		{makePack, "space", "/mnt/wiki/manual", "unavailable"},
		{makePack, "page", "/mnt/space/manual", "write"},
		{makePack, "unknown", "/mnt/space/other", "kind"},
		{makePack, "", "/mnt/space/ordinary", "kind"},
		{write, "page", "/mnt/space/manual", "/mnt/wiki"},
		{write, "page", "/mnt/wiki/manual/pages/parent/nested", "/mnt/wiki"},
		{write, "memory", "/mnt/MEMORY.md", "/mnt/index"},
		{write, "memory", "/mnt/index/nested/item.md", "/mnt/index"},
		{write, "memory", "/mnt/space/item.txt", ".md"},
		{write, "skill", "/mnt/space/review/SKILL.md", "/mnt/skill-packs"},
		{write, "skill", "/mnt/skill-packs/writing/review/SKILL.md", "mkdir"},
		{write, "skill", "/mnt/skill-packs/writing/a/b/SKILL.md", "/mnt/skill-packs"},
		{write, "sticker", "/mnt/space/test.png", "copy"},
		{copyFile, "sticker", "ssh://dev/mnt/sticker-packs/photos/cat.png", "local"},
		{copyFile, "sticker", "/mnt/space/cat.png", "/mnt/sticker-packs"},
		{copyFile, "sticker", "/mnt/sticker-packs/photos/cat.png", "mkdir"},
	} {
		args := map[string]string{"kind": test.kind, "path": test.dest}
		switch test.command.Info().Name {
		case "write":
			args["content"] = "test"
		case "copy":
			args = map[string]string{"kind": test.kind, "from": "missing", "to": test.dest}
		}
		got := invoke(t, test.command, args)
		if !got.IsError || !strings.Contains(got.Content, test.hint) {
			t.Errorf("%s %q: %s, want error mentioning %q", test.kind, test.dest, got.Content, test.hint)
		}
	}
	for _, root := range []string{SkillPacksRoot, StickerPacksRoot, IndexRoot, SpaceRoot + "/Projects", SpaceRoot + "/tmp"} {
		items, err := files.namespace().List(ctx, root)
		if err != nil || len(items) != 0 {
			t.Fatalf("failed creation left entries in %s: %v, %v", root, items, err)
		}
	}
	if roots, err := store.List(ctx, "one", "/"); err != nil || len(roots) != 2 {
		t.Fatalf("unexpected ordinary files: %+v, %v", roots, err)
	}
	if got := invoke(t, write, map[string]string{"path": "/tmp/plain.txt", "content": "plain"}); got.IsError {
		t.Fatal(got)
	}
	if got := invoke(t, copyFile, map[string]string{"from": "/tmp", "to": "backup"}); got.IsError {
		t.Fatal(got)
	}
	if got, err := store.Read(ctx, "one", "/Projects/backup/plain.txt"); err != nil || string(got) != "plain" {
		t.Fatalf("ordinary directory copy: %q, %v", got, err)
	}
	files.HideMemory = true
	for _, name := range []string{"note.md", "/mnt/index/note.md"} {
		if got := invoke(t, files.Tools().Write(), map[string]string{"kind": "memory", "path": name, "content": "hidden"}); !got.IsError {
			t.Fatalf("hidden memory accepted: %v", got)
		}
	}
	pack := invoke(t, makePack, map[string]string{"kind": "skill_pack", "path": "简报 #1"})
	var receipt libraryResult
	if err := json.Unmarshal([]byte(pack.Content), &receipt); err != nil || receipt.Path != "local:///mnt/skill-packs/%E7%AE%80%E6%8A%A5%20%231" {
		t.Fatalf("relative pack: %s, %v", pack.Content, err)
	}
	parent, err := store.Stat(ctx, "one", "/Projects")
	if err != nil {
		t.Fatal(err)
	}
	if entry, err := store.LibraryEntry(ctx, "one", receipt.ID); err != nil || entry.ParentID != parent.ID {
		t.Fatalf("wrong pack parent: %+v, %v", entry, err)
	}
	files.Cwd = "sftp://dev/mnt/space"
	if got := invoke(t, files.Tools().Mkdir(), map[string]string{"kind": "skill_pack", "path": "remote"}); !got.IsError {
		t.Fatal(got)
	}
	if got := invoke(t, files.Tools().Write(), map[string]string{"kind": "skill", "path": receipt.Path + "/example/SKILL.md", "content": "instructions"}); got.IsError {
		t.Fatal(got)
	}
}

func TestLibraryPackMembers(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	owner := Files{Store: store, Account: "one"}
	other := Files{Store: store, Account: "two"}
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "two", "/source/cat.png", icon.Bytes(), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "two", "/bad.png", []byte("text"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, mount, member string
	}{
		{"skill_pack", SkillPacksRoot, "/demo/SKILL.md"},
		{"sticker_pack", StickerPacksRoot, "/images/cat.png"},
	} {
		result := invoke(t, owner.Tools().Mkdir(), map[string]string{"kind": tc.kind, "path": tc.mount + "/test"})
		var pack libraryResult
		if err := json.Unmarshal([]byte(result.Content), &pack); err != nil {
			t.Fatalf("%s: %s", tc.kind, result.Content)
		}
		sharefixture.Join(t, ctx, store, "one", "two", blob.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
		shared := SharedRoot + "/" + pack.ID
		write := other.Tools().Write()
		copyFile := other.Tools().Copy()
		skill := func(content string) tool.Result {
			return invoke(t, write, map[string]string{"kind": "skill", "path": shared + "/demo/SKILL.md", "content": content})
		}
		sticker := func(from string) tool.Result {
			return invoke(t, copyFile, map[string]string{"kind": "sticker", "from": from, "to": shared + "/images/cat.png"})
		}
		if !skill("content").IsError || !sticker("source/cat.png").IsError {
			t.Fatalf("viewer created an entry in %s", shared)
		}
		if _, err := store.UpdateMember(ctx, "one", pack.ID, "two", blob.ShareEditor); err != nil {
			t.Fatal(err)
		}
		if !skill("  ").IsError || !sticker("source").IsError || !sticker("bad.png").IsError {
			t.Fatalf("invalid source accepted in %s", shared)
		}
		create := func() tool.Result { return skill("instructions") }
		if tc.kind == "skill_pack" {
			if !sticker("source/cat.png").IsError {
				t.Fatal("sticker in skill pack")
			}
		} else {
			if !skill("instructions").IsError {
				t.Fatal("skill in sticker pack")
			}
			create = func() tool.Result { return sticker("source/cat.png") }
		}
		if items, err := other.namespace().List(ctx, shared); err != nil || len(items) != 0 {
			t.Fatalf("failed writes left entries: %v, %v", items, err)
		}
		got := create()
		var receipt libraryResult
		if err := json.Unmarshal([]byte(got.Content), &receipt); err != nil || !strings.HasPrefix(receipt.Path, "local://"+shared+"/") {
			t.Fatalf("shared receipt: %s, %v", got.Content, err)
		}
		if entry, err := store.LibraryEntry(ctx, "one", receipt.ID); err != nil || entry.Kind != strings.TrimSuffix(tc.kind, "_pack") {
			t.Fatalf("wrong member: %+v, %v", entry, err)
		}
		if !create().IsError {
			t.Fatal("duplicate creation replaced existing entry")
		}
		if err := store.RemoveMember(ctx, "one", pack.ID, "two"); err != nil {
			t.Fatal(err)
		}
		if _, err := other.namespace().Stat(ctx, shared+tc.member); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("revoked share still visible: %v", err)
		}
	}
}
