package blob

import (
	"bytes"
	"errors"
	"io/fs"
	"path"
	"strings"
	"testing"
)

func TestOKFRealFileOperations(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	body := strings.Repeat("raw  \r\n", 12000)
	for _, typ := range []string{"page", "memory", "skill"} {
		t.Run(typ, func(t *testing.T) {
			name := "/Group/" + typ
			copyName := "/Copy " + typ
			renamed := "/New " + typ
			file := func(name string) string {
				if typ == "skill" {
					return name + "/SKILL.md"
				}
				return name + ".md"
			}
			raw := "---\ntype: " + typ + "\ntitle: wrong\nname: original\ncustom: 17\n---\n" + body
			_, err := s.WriteStream(ctx, "one", file(name), strings.NewReader(raw), 0600, true, false, "")
			check(err)
			node := func(name string) string {
				if typ == "skill" {
					return name
				}
				return file(name)
			}
			check(s.Copy(ctx, "one", node(name), node(copyName)))
			check(s.Rename(ctx, "one", node(name), node(renamed)))
			for _, target := range []string{renamed, copyName} {
				data, err := s.Read(ctx, "one", file(target))
				check(err)
				doc, err := ParseEditorDocument(string(data))
				check(err)
				if doc.Fields["title"] != path.Base(target) || doc.Fields["custom"] != 17 || doc.Markdown != body || typ == "skill" && doc.Fields["name"] != path.Base(target) {
					t.Fatalf("unexpected document %v (%d bytes)", doc.Fields, len(doc.Markdown))
				}
			}
			roots := []SearchRoot{{Account: "one", Scope: Space, Path: "/", Virtual: "/mnt", Type: typ}}
			first, err := s.SearchNodes(ctx, "one", roots, "", "", 1)
			check(err)
			second, err := s.SearchNodes(ctx, "one", roots, "", first.NextCursor, 1)
			check(err)
			if len(first.Hits) != 1 || len(second.Hits) != 1 || first.NextCursor == "" || second.NextCursor != "" || first.Hits[0].ID == second.Hits[0].ID {
				t.Fatalf("unexpected pages %+v and %+v", first, second)
			}
		})
	}
}

func TestChatUploadNormalizesOKFAtFinalPath(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	const name = "book.md"
	if err := s.Write(ctx, "one", DefaultChatFolder+"/"+name, []byte("taken"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	const raw = "---\ntitle: stale\ntype: memory\n---\nhello"
	first, rev, err := s.CreateChatUpload(ctx, "one", "key", name, strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	again, revision, err := s.CreateChatUpload(ctx, "one", "key", name, strings.NewReader(raw))
	if err != nil || first != again || rev != revision {
		t.Fatalf("retry %v %v %v", first, again, err)
	}
	content, err := s.ChatFileContent(ctx, "one", first.Path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := s.ReadDownload(ctx, content)
	if err != nil || !bytes.Contains(data, []byte("title: "+strings.TrimSuffix(first.Name, ".md"))) || first.Name == name {
		t.Fatalf("unexpected upload %q, %v", data, err)
	}
}

func TestSkillCompanionEditDoesNotOverwriteCollaboratingManifest(t *testing.T) {
	ctx := t.Context()
	s, _ := testLibrary(t, 0)
	dir, err := s.CreateLibrarySkill(ctx, "one", "root", "draft")
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.GetLibrarySkill(ctx, "one", dir.ID)
	if err != nil {
		t.Fatal(err)
	}
	const latest = "---\ntype: skill\ntitle: draft\n---\ncoedited"
	if err := s.Write(ctx, "one", "/draft/SKILL.md", []byte(latest), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	text := "helper"
	edit := SkillEdit{Revision: before.Revision, Changes: []SkillFileChange{{Path: "scripts/demo", Text: &text}}}
	stale := edit
	stale.Body = &text
	if _, err = s.SaveLibrarySkill(ctx, "one", dir.ID, stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale manifest write: %v", err)
	}
	current, err := s.SaveLibrarySkill(ctx, "one", dir.ID, edit)
	if err != nil || current.Body != "coedited" {
		t.Fatalf("companion save: %v, %v", current, err)
	}
	if _, err = s.SaveLibrarySkill(ctx, "one", dir.ID, edit); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale companion write: %v", err)
	}
}

func TestOKFDirectAndInheritedEditorPermissions(t *testing.T) {
	ctx := t.Context()
	s, _ := testLibrary(t, 0)
	dir, err := s.CreateLibraryNode(ctx, "one", "folder", "notes", "root")
	if err != nil {
		t.Fatal(err)
	}
	memory, err := s.CreateLibraryMemory(ctx, "one", dir.ID, LibraryMemoryFields{Title: "entry", Markdown: "first"})
	if err != nil {
		t.Fatal(err)
	}
	id := memory.Entry.ID
	for _, target := range []string{dir.ID, id} {
		acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, target, ShareEditor))
	}
	name := "renamed"
	moved, err := s.UpdateLibraryNode(ctx, "two", id, &name, nil)
	if err != nil || moved.Path != "/notes/renamed.md" || moved.Title != name || moved.ShareID != dir.ID || !moved.CanRemoveShare {
		t.Fatalf("unexpected inherited editor result: %+v %v", moved, err)
	}
	if err := s.RemoveMember(ctx, "one", dir.ID, "two"); err != nil {
		t.Fatal(err)
	}
	name = "forbidden"
	if _, err = s.UpdateLibraryNode(ctx, "two", id, &name, nil); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("direct grant allowed rename after folder revocation: %v", err)
	}
	if remaining, err := s.GetLibraryMemory(ctx, "two", id); err != nil || remaining.Title != "renamed" || remaining.Markdown != "first" {
		t.Fatalf("direct grant lost: %v %v", remaining, err)
	}
}
