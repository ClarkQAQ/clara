package blob

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/file"
	"clara/internal/selected/settings/cloud"
)

func zipFixture(t *testing.T, count int) []byte {
	t.Helper()
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	for i := range count {
		member, err := w.Create(fmt.Sprintf("file%06d.txt", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(member, "test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func queueZip(t *testing.T, s *Store, data []byte) *ent.ArchiveJob {
	t.Helper()
	return queueZipInto(t, s, data, "one", "root")
}

func queueZipInto(t *testing.T, s *Store, data []byte, actor, target string) *ent.ArchiveJob {
	t.Helper()
	ctx := t.Context()
	job, err := s.CreateArchive(ctx, actor, ArchiveRequest{Operation: "import", Name: "plain.zip", Target: target, Size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	job, err = s.AppendArchive(ctx, actor, job.ID, 0, int64(len(data)), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestArchiveSharedCreators(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	team, err := s.CreateLibraryNode(ctx, "one", "folder", "Team", "root")
	if err != nil {
		t.Fatal(err)
	}
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, team.ID, ShareEditor))
	if err := s.Write(ctx, "one", "/Team/file000000.txt", []byte("old"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	job := queueZipInto(t, s, zipFixture(t, 2), "two", team.ID)
	if err := s.runArchive(ctx, job); err != nil {
		t.Fatal(err)
	}
	job, err = s.ChangeArchive(ctx, "two", job.ID, "overwrite")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.runArchive(ctx, job); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"file000000.txt": "one", "file000001.txt": "two"} {
		entry, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: "/Team/" + name})
		if err != nil || entry.CreatorID != want {
			t.Fatalf("creator of %s = %q, want %q, %v", name, entry.CreatorID, want, err)
		}
	}
}

func TestArchiveLimits(t *testing.T) {
	data := zipFixture(t, 2)
	size := int64(len(data))
	for _, tc := range []struct {
		name            string
		compressed      int64
		expanded, count int
		want            error
	}{
		{"unlimited", 0, 0, 0, nil},
		{"exact", size, 8, 2, nil},
		{"compressed", size - 1, 0, 0, ErrZipSize},
		{"expanded", 0, 7, 0, ErrZipExpanded},
		{"count", 0, 0, 1, ErrZipEntries},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, db := testLibrary(t, 0)
			v := runtimesettings.Defaults()
			v.Overrides = runtimesettings.Limits{ZipBytes: tc.compressed, TreeBytes: tc.expanded, TreeEntries: tc.count}
			settings, err := runtimesettings.OpenWithDefaults(ctx, db, v)
			if err != nil {
				t.Fatal(err)
			}
			s.UseRuntimeSettings(settings)
			job, err := s.CreateArchive(ctx, "one", ArchiveRequest{Operation: "import", Name: "plain.zip", Target: "root", Size: size})
			if err == nil {
				job, err = s.AppendArchive(ctx, "one", job.ID, 0, size, bytes.NewReader(data))
			}
			if err == nil {
				err = s.runArchive(ctx, job)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if _, err = s.Stat(ctx, "one", "/file000000.txt"); (err == nil) != (tc.want == nil) {
				t.Fatal("unexpected visibility", err)
			}
		})
	}
}

func TestArchiveAtomicPublish(t *testing.T) {
	ctx := t.Context()
	s, db := testLibrary(t, 0)
	const count, failAt = 110, 105
	job := queueZip(t, s, zipFixture(t, count))
	expected := errors.New("interrupt publication")
	created := 0
	db.File.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if m.Op() == ent.OpCreate {
				created++
				if created == failAt {
					return nil, expected
				}
			}
			return next.Mutate(ctx, m)
		})
	})
	if err := s.runArchive(ctx, job); !errors.Is(err, expected) {
		t.Fatalf("expected failure at %d, got %d: %v", failAt, created, err)
	}
	if n, err := db.File.Query().Where(file.AccountIDEQ("one"), file.NamespaceEQ(string(Space))).Count(ctx); err != nil || n != 0 {
		t.Fatalf("partial publication of %d entries: %v", n, err)
	}
	job, err := s.Archive(ctx, "one", job.ID)
	if err != nil || job.State != "failed" {
		t.Fatal(job, err)
	}
	job, err = s.ChangeArchive(ctx, "one", job.ID, "retry")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.runArchive(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err = s.runArchive(ctx, job); !ent.IsNotFound(err) {
		t.Fatalf("replayed completed job: %v", err)
	}
	if created != failAt+count {
		t.Fatal("unexpected writes", created)
	}
	if err = s.CleanArchives(ctx, time.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.archiveDir(job.ID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	data, err := s.Read(ctx, "one", "/file000000.txt")
	if err != nil || string(data) != "test" {
		t.Fatal(data, err)
	}
}

func TestArchiveInterruptDuringOverwrite(t *testing.T) {
	for _, action := range []string{"cancel", "restart"} {
		t.Run(action, func(t *testing.T) {
			s, db := testLibrary(t, 0)
			ctx, end := context.WithTimeout(t.Context(), 20*time.Second)
			defer end()
			const first = "/file000000.txt"
			if err := s.Write(ctx, "one", first, []byte("original"), 0600, false, false); err != nil {
				t.Fatal(err)
			}
			job := queueZip(t, s, zipFixture(t, 4))
			if err := s.runArchive(ctx, job); err != nil {
				t.Fatal(err)
			}
			job, err := s.ChangeArchive(ctx, "one", job.ID, "overwrite")
			if err != nil {
				t.Fatal(err)
			}
			started := make(chan struct{})
			writes := 0
			db.File.Use(func(next ent.Mutator) ent.Mutator {
				return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
					if m.Op() == ent.OpCreate {
						writes++
						if writes == 2 {
							close(started)
							<-ctx.Done()
							return nil, ctx.Err()
						}
					}
					return next.Mutate(ctx, m)
				})
			})
			run, stop := context.WithCancel(ctx)
			defer stop()
			result := make(chan error, 1)
			go func() { result <- s.runArchive(run, job) }()
			select {
			case <-started:
			case err = <-result:
				t.Fatalf("unexpected completion: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if action == "cancel" {
				if _, err = s.ChangeArchive(ctx, "one", job.ID, action); err != nil {
					t.Fatal(err)
				}
			} else {
				stop()
			}
			if err = <-result; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if data, err := s.Read(ctx, "one", first); err != nil || string(data) != "original" {
				t.Fatalf("lost overwritten file: %s, %v", data, err)
			}
			if _, err = s.Stat(ctx, "one", "/file000001.txt"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			if action == "cancel" {
				if current, err := s.Archive(ctx, "one", job.ID); err != nil || current.State != "cancelled" {
					t.Fatal(current, err)
				}
				return
			}
			worker, shutdown := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() {
				defer close(done)
				s.RunArchives(worker, slog.Default())
			}()
			defer func() {
				shutdown()
				<-done
			}()
			for {
				current, err := s.Archive(ctx, "one", job.ID)
				if err != nil || current.State == "failed" {
					t.Fatal(current, err)
				}
				if current.State == "done" {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			for i := range 4 {
				name := fmt.Sprintf("/file%06d.txt", i)
				if data, err := s.Read(ctx, "one", name); err != nil || string(data) != "test" {
					t.Fatal(name, err)
				}
			}
			if n, err := db.File.Query().Where(file.AccountIDEQ("one"), file.NamespaceEQ(string(Space))).Count(ctx); err != nil || n != 4 {
				t.Fatalf("committed %d entries: %v", n, err)
			}
		})
	}
}

func TestArchiveConflictRecheck(t *testing.T) {
	ctx := t.Context()
	s, _ := testLibrary(t, 0)
	name := "/file000001.txt"
	if err := s.Write(ctx, "one", name, []byte("old"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	job := queueZip(t, s, zipFixture(t, 4))
	if err := s.runArchive(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, "one", name, []byte("changed"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	job, err := s.ChangeArchive(ctx, "one", job.ID, "overwrite")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.runArchive(ctx, job); !errors.Is(err, ErrZipChanged) {
		t.Fatal(err)
	}
	data, err := s.Read(ctx, "one", name)
	if err != nil || string(data) != "changed" {
		t.Fatal(data, err)
	}
	if _, err = s.Stat(ctx, "one", "/file000000.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestArchiveFolderReplacesSkill(t *testing.T) {
	for _, policy := range []string{"rename", "overwrite"} {
		t.Run(policy, func(t *testing.T) {
			ctx := t.Context()
			s, _ := testLibrary(t, 0)
			if _, err := s.CreateSkill(ctx, "one", "root", "draft", []byte("---\ntype: skill\ntitle: draft\n---\noriginal")); err != nil {
				t.Fatal(err)
			}
			var data bytes.Buffer
			zw := zip.NewWriter(&data)
			member, err := zw.Create("draft/SKILL.md")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(member, "plain"); err != nil {
				t.Fatal(err)
			}
			if err = zw.Close(); err != nil {
				t.Fatal(err)
			}
			job := queueZip(t, s, data.Bytes())
			if err = s.runArchive(ctx, job); err != nil {
				t.Fatal(err)
			}
			job, err = s.Archive(ctx, "one", job.ID)
			if err != nil || job.State != "waiting" || job.Conflicts != 1 {
				t.Fatal(job, err)
			}
			job, err = s.ChangeArchive(ctx, "one", job.ID, policy)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.runArchive(ctx, job); err != nil {
				t.Fatal(err)
			}
			folder := "/draft"
			if policy == "rename" {
				original, err := s.Read(ctx, "one", "/draft/SKILL.md")
				if err != nil || !strings.HasSuffix(string(original), "original") {
					t.Fatal(string(original), err)
				}
				folder = "/draft (2)"
			}
			entry, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: folder})
			if err != nil || entry.Kind != "folder" {
				t.Fatal(entry, err)
			}
			body, err := s.Read(ctx, "one", folder+"/SKILL.md")
			if err != nil || string(body) != "plain" {
				t.Fatal(string(body), err)
			}
		})
	}
}

func TestExplicitSkillZip(t *testing.T) {
	for _, prefix := range []string{"", "draft/"} {
		t.Run(prefix+"SKILL.md", func(t *testing.T) {
			s, _ := testLibrary(t, 0)
			var data bytes.Buffer
			zipWriter := zip.NewWriter(&data)
			for _, name := range []string{"SKILL.md", "scripts/check.sh"} {
				w, err := zipWriter.Create(prefix + name)
				if err != nil {
					t.Fatal(err)
				}
				body := "content"
				if name == "SKILL.md" {
					body = "---\nname: draft\n---\ncontent"
				}
				if _, err = io.WriteString(w, body); err != nil {
					t.Fatal(err)
				}
			}
			if err := zipWriter.Close(); err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			size := int64(data.Len())
			job, err := s.CreateArchive(ctx, "one", ArchiveRequest{Operation: "skill", Target: "root", Name: "draft.zip", Size: size})
			if err != nil {
				t.Fatal(err)
			}
			job, err = s.AppendArchive(ctx, "one", job.ID, 0, size, &data)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.runArchive(ctx, job); err != nil {
				t.Fatal(err)
			}
			item, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: "/draft"})
			if err != nil || item.Kind != "skill" {
				t.Fatal(item, err)
			}
			body, err := s.Read(ctx, "one", "/draft/scripts/check.sh")
			if err != nil || string(body) != "content" {
				t.Fatal(body, err)
			}
		})
	}
}

func namedArchive(t *testing.T, name, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	part, err := w.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(part, body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestArchiveDetectsOKFWithoutComments(t *testing.T) {
	ctx := t.Context()
	s, _ := testLibrary(t, 0)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const prefix = "---\ntype: page\ntitle: guide\n---\n"
	check(s.Write(ctx, "one", "/guide.md", []byte(prefix+"old"), 0600, false, false))
	entry, err := s.Stat(ctx, "one", "/guide.md")
	check(err)
	check(s.SetLibraryFavorite(ctx, "one", entry.ID, true))
	link := createTestShareLink(t, ctx, s, entry.ID, ShareViewer)
	acceptTestShareLink(t, ctx, s, link)
	raw := prefix + strings.Repeat("keep original libfile_literal\n", 10000)
	for _, modify := range []bool{true, false} {
		job := queueZip(t, s, namedArchive(t, "guide.md", raw))
		check(s.runArchive(ctx, job))
		if modify {
			_, err = s.PatchMeta(ctx, "one", "/guide.md", map[string]any{"label": "saved"}, 0)
			check(err)
		}
		job, err = s.ChangeArchive(ctx, "one", job.ID, "overwrite")
		check(err)
		err = s.runArchive(ctx, job)
		if modify {
			if !errors.Is(err, ErrZipChanged) {
				t.Fatalf("concurrent metadata change lost: %v", err)
			}
			continue
		}
		check(err)
	}
	now, err := s.Stat(ctx, "one", "/guide.md")
	check(err)
	item, err := s.LibraryEntry(ctx, "one", entry.ID)
	check(err)
	content, _, err := s.SharedReadVersion(ctx, "two", entry.ID, "/")
	check(err)
	if item.Kind != "page" || !item.Favorite || entry.ID != now.ID || now.MetaRevision < 2 || string(content) != raw {
		t.Fatalf("incorrect replacement %v %v (%d bytes)", now, item, len(content))
	}
	_, err = s.CreateLibraryNode(ctx, "one", "folder", "draft", "root")
	check(err)
	job := queueZip(t, s, namedArchive(t, "draft/SKILL.md", "---\nname: example\n---\nnotes"))
	check(s.runArchive(ctx, job))
	current, err := s.Archive(ctx, "one", job.ID)
	check(err)
	if current.State != "waiting" || current.Conflicts != 1 {
		t.Fatalf("folder changed to skill without conflict: %v", current)
	}
}

func TestSkillZipRejectsInvalidManifest(t *testing.T) {
	ctx := t.Context()
	s, _ := testLibrary(t, 0)
	body := namedArchive(t, "SKILL.md", "ordinary markdown")
	size := int64(len(body))
	job, err := s.CreateArchive(ctx, "one", ArchiveRequest{Operation: "skill", Target: "root", Name: "bundle.zip", Size: size})
	if err != nil {
		t.Fatal(err)
	}
	job, err = s.AppendArchive(ctx, "one", job.ID, 0, size, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.runArchive(ctx, job); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("invalid skill accepted: %v", err)
	}
	if _, err = s.Stat(ctx, "one", "/bundle"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("incomplete import: %v", err)
	}
}
