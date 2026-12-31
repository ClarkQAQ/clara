package blob

import (
	"bytes"
	"errors"
	"io/fs"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/settings/cloud"
)

func queueExtraction(t *testing.T, s *Store, name string, data []byte) *ent.ArchiveJob {
	t.Helper()
	ctx := t.Context()
	if err := s.Write(ctx, "one", name, data, 0600, true, false); err != nil {
		t.Fatal(err)
	}
	source, err := s.Stat(ctx, "one", name)
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.CreateArchive(ctx, "one", ArchiveRequest{Operation: "extract", IDs: []string{source.ID}})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestArchiveExtractLayout(t *testing.T) {
	for _, tc := range []struct{ member, result string }{
		{"guide.txt", "guide.txt"},
		{"kit.v1/guide.txt", "guide.txt"},
		{"other/guide.txt", "other/guide.txt"},
		{"kit.v1", "kit.v1"},
	} {
		t.Run(tc.member, func(t *testing.T) {
			s, _ := testLibrary(t, 0)
			ctx := t.Context()
			const source = "/team/kit.v1.ZIP"
			data := namedArchive(t, tc.member, "new")
			job := queueExtraction(t, s, source, data)
			if err := s.Write(ctx, "one", "/team/kit.v1/keep", []byte("old"), 0600, true, false); err != nil {
				t.Fatal(err)
			}
			if err := s.Write(ctx, "one", "/team/kit.v1 (2)", []byte("taken"), 0600, false, false); err != nil {
				t.Fatal(err)
			}
			if err := s.runArchive(ctx, job); err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string][]byte{
				source: data, "/team/kit.v1/keep": []byte("old"), "/team/kit.v1 (2)": []byte("taken"),
				"/team/kit.v1 (3)/" + tc.result: []byte("new"),
			} {
				if got, err := s.Read(ctx, "one", name); err != nil || !bytes.Equal(got, want) {
					t.Fatalf("unexpected content at %s: %q, %v", name, got, err)
				}
			}
		})
	}
}

func TestArchiveExtractConcurrentSkills(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	manifest := "---\nname: original\n---\nKeep this body"
	first := queueExtraction(t, s, "/tool.zip", namedArchive(t, "SKILL.md", manifest))
	source, err := s.Stat(ctx, "one", "/tool.zip")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateArchive(ctx, "one", ArchiveRequest{Operation: "extract", IDs: []string{source.ID}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for _, job := range []*ent.ArchiveJob{first, second} {
		go func() { done <- s.runArchive(ctx, job) }()
	}
	if err = errors.Join(<-done, <-done); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tool", "tool (2)"} {
		skill, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: "/" + name})
		if err != nil || skill.Kind != "skill" {
			t.Fatalf("missing skill %q: %+v %v", name, skill, err)
		}
		body, err := s.Read(ctx, "one", skill.Path+"/SKILL.md")
		if err != nil || !strings.HasSuffix(string(body), "Keep this body") || !strings.Contains(string(body), name) {
			t.Fatalf("manifest %q: %s, %v", name, body, err)
		}
	}
}

func TestArchiveExtractCountsDestination(t *testing.T) {
	ctx := t.Context()
	s, db := testLibrary(t, 0)
	v := runtimesettings.Defaults()
	v.Overrides = runtimesettings.Limits{TreeEntries: 2}
	settings, err := runtimesettings.OpenWithDefaults(ctx, db, v)
	if err != nil {
		t.Fatal(err)
	}
	s.UseRuntimeSettings(settings)
	for _, name := range []string{"readme", "kit/readme"} {
		job := queueExtraction(t, s, "/"+name+"/kit.zip", namedArchive(t, name, "test"))
		if err := s.runArchive(ctx, job); err != nil {
			t.Fatalf("two entries including the destination: %v", err)
		}
	}
	job := queueExtraction(t, s, "/larger.zip", zipFixture(t, 2))
	if err := s.runArchive(ctx, job); !errors.Is(err, ErrZipEntries) {
		t.Fatalf("expected entry limit: %v", err)
	}
	if _, err := s.Stat(ctx, "one", "/larger"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("oversize archive left an extraction directory", err)
	}
}

func TestArchiveExtractRequiresWritableParent(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	job := queueExtraction(t, s, "/team/files.zip", zipFixture(t, 1))
	source, err := s.Stat(ctx, "one", "/team/files.zip")
	if err != nil {
		t.Fatal(err)
	}
	request := ArchiveRequest{Operation: "extract", IDs: []string{source.ID}}
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, job.Target, ShareViewer))
	for _, direct := range []bool{false, true} {
		if direct {
			acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, source.ID, ShareEditor))
		}
		item, err := s.LibraryEntry(ctx, "two", source.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.LibraryActions(ctx, "two", &item); err != nil || item.CanExtract {
			t.Fatalf("unexpected actions: %+v, %v", item, err)
		}
		if _, err := s.CreateArchive(ctx, "two", request); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("extraction with read-only parent: %v", err)
		}
	}
	if _, err := s.UpdateMember(ctx, "one", job.Target, "two", ShareEditor); err != nil {
		t.Fatal(err)
	}
	shared, err := s.CreateArchive(ctx, "two", request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateMember(ctx, "one", job.Target, "two", ShareViewer); err != nil {
		t.Fatal(err)
	}
	if err := s.runArchive(ctx, shared); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("permission downgrade: %v", err)
	}
}

func TestArchiveExtractFailureAndRetry(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	data := zipFixture(t, 2)
	job := queueExtraction(t, s, "/files.zip", data)
	if err := s.Write(ctx, "one", "/files.zip", zipFixture(t, 1), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := s.runArchive(ctx, job); !errors.Is(err, ErrZipChanged) {
		t.Fatalf("changed source: %v", err)
	}
	if _, err := s.Stat(ctx, "one", "/files"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("unexpected publication", err)
	}
	if err := s.Write(ctx, "one", "/files.zip", data, 0600, false, true); err != nil {
		t.Fatal(err)
	}
	job, err := s.ChangeArchive(ctx, "one", job.ID, "retry")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.runArchive(ctx, job); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Stat(ctx, "one", "/files/file000001.txt"); err != nil {
		t.Fatal(err)
	}
	broken := queueExtraction(t, s, "/broken.zip", []byte("broken"))
	if err = s.runArchive(ctx, broken); err == nil {
		t.Fatal("invalid archive accepted")
	}
	if _, err = s.Stat(ctx, "one", "/broken"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("invalid archive left an extraction directory", err)
	}
	if err = s.Write(ctx, "one", "/other.rar", data, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	other, err := s.Stat(ctx, "one", "/other.rar")
	if err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]string{nil, {other.ID}, {other.ID, other.ID}} {
		if _, err = s.CreateArchive(ctx, "one", ArchiveRequest{Operation: "extract", IDs: ids}); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("unexpected extraction for %v: %v", ids, err)
		}
	}
}
