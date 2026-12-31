package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/config"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
	"clara/internal/testutil/sharefixture"
)

func TestClearArchiveHistory(t *testing.T) {
	f := testLibrary(t, 0)
	ctx := t.Context()
	db := f.app.Auth.DB
	var jobs []*ent.ArchiveJobCreate
	add := func(actor, id, state string) {
		jobs = append(jobs, db.ArchiveJob.Create().SetID(id).SetAccountID(actor).
			SetName("files.zip").SetOperation("import").SetState(state).SetCreatedAt(1).SetUpdatedAt(1))
	}
	for i := range 54 {
		add("one", strconv.Itoa(i), "done")
	}
	add("one", "failed", "failed")
	add("one", "cancelled", "cancelled")
	for _, state := range []string{"queued", "running", "waiting", "uploading"} {
		add("one", state, state)
	}
	add("two", "other", "done")
	if err := db.ArchiveJob.CreateBulk(jobs...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	const endpoint = "/api/library/archives"
	list := func(actor string) []*ent.ArchiveJob {
		var rows []*ent.ArchiveJob
		response := f.request(t, actor, "GET", endpoint, nil, 200)
		if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	for _, want := range []string{"56", "0"} {
		response := f.request(t, "one", "POST", endpoint+"?action=clear", nil, 200)
		if got := strings.TrimSpace(response.Body.String()); got != want {
			t.Fatalf("cleared %s jobs, want %s", got, want)
		}
	}
	if rows := list("one"); len(rows) != 4 || rows[0].ID != "waiting" || rows[1].ID != "uploading" ||
		rows[2].ID != "running" || rows[3].ID != "queued" {
		t.Fatalf("unfinished jobs: %v", rows)
	}
	if rows := list("two"); len(rows) != 1 || rows[0].ID != "other" {
		t.Fatalf("other account: %v", rows)
	}
	f.request(t, "one", "POST", endpoint+"?id=failed&action=retry", nil, 200)
	if rows := list("one"); len(rows) != 5 || rows[4].State != "queued" {
		t.Fatalf("retry: %v", rows)
	}
}

func TestArchiveRoundTrip(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testArchiveRoundTrip(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { testArchiveRoundTrip(t, postgresfixture.DSN(t)) })
}

func testArchiveRoundTrip(t *testing.T, dsn string) {
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), DatabaseURL: dsn, BlobBackend: "localfs", MaxFileBytes: 1 << 20}
	db, err := store.Initialize(ctx, store.Config{DataRoot: cfg.DataRoot, DatabaseURL: dsn})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(err)
	defer db.Close()
	f := newLibraryFixture(t, cfg, db, 0)
	s := f.app.Blobs
	pages := knowledge.New(db, s)
	f.app.Knowledge = pages
	start := func() func() {
		run, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); s.RunArchives(run, slog.Default()) }()
		return func() { stop(); <-done }
	}
	dir, err := s.CreateLibraryNode(ctx, "one", "folder", "设计", "root")
	check(err)
	sharefixture.Join(t, ctx, s, "one", "two", sharing.ShareTarget{EntryID: dir.ID}, blob.ShareEditor)
	p, err := pages.CreatePage(ctx, "two", knowledge.CreatePageInput{ParentID: dir.ID, Title: "规范", Markdown: "正文", Description: "Guide", Tags: []string{"test"}})
	check(err)
	sharefixture.Join(t, ctx, s, "one", "two", sharing.ShareTarget{EntryID: p.ID}, blob.ShareViewer)
	if got, err := pages.GetPage(ctx, "two", p.ID); err != nil || got.Role != "editor" {
		t.Fatalf("inherited access: %+v %v", got, err)
	}
	root := "root"
	_, err = s.UpdateLibraryNode(ctx, "one", p.ID, nil, &root)
	check(err)
	if got, err := pages.GetPage(ctx, "two", p.ID); err != nil || got.Role != "viewer" {
		t.Fatalf("direct access: %+v %v", got, err)
	}
	if _, err = s.WriteLibraryContent(ctx, "two", p.ID, "rev", strings.NewReader("no")); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("downgrade: %v", err)
	}
	_, err = s.UpdateLibraryNode(ctx, "one", p.ID, nil, &dir.ID)
	check(err)
	skill, err := s.CreateSkill(ctx, "one", dir.ID, "配色", []byte("---\nname: palette\n---\nInstructions"))
	check(err)
	check(s.Write(ctx, "one", skill.Path+"/scripts/run", []byte("script"), 0755, true, false))
	var picture bytes.Buffer
	check(png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	err = s.SharedWrite(ctx, "two", dir.ID, "/收到.png", picture.Bytes(), 0600, false, false, "")
	check(err)
	_, err = s.PatchMeta(ctx, "one", dir.Path+"/收到.png", map[string]any{"description": "收到啦", "tags": []string{"ok"}}, 0)
	check(err)
	check(s.Write(ctx, "one", dir.Path+"/ordinary.png", picture.Bytes(), 0600, true, false))
	check(s.Write(ctx, "one", dir.Path+"/SKILL.md", []byte("ordinary"), 0600, true, false))
	_, err = s.CreateLibraryNode(ctx, "one", "folder", "empty", dir.ID)
	check(err)
	duplicate, err := s.CopyLibraryNode(ctx, "one", dir.ID, "root", "副本")
	check(err)
	copied, err := s.Stat(ctx, "one", duplicate.Path+"/规范.md")
	check(err)
	if copied.ID == p.ID {
		t.Fatal("original page ID reused")
	}
	if _, err = pages.GetPage(ctx, "two", copied.ID); err == nil {
		t.Fatal("shared the copy")
	}
	changed := "新版"
	_, err = s.UpdateLibraryNode(ctx, "one", copied.ID, &changed, nil)
	check(err)
	renamed, err := pages.GetPage(ctx, "one", copied.ID)
	check(err)
	if renamed.Title != changed || !strings.Contains(renamed.Markdown, "正文") {
		t.Fatal(renamed)
	}
	const endpoint = "/api/library/archives"
	request := func(actor, method, query string, body any) *ent.ArchiveJob {
		var out ent.ArchiveJob
		data, _ := json.Marshal(body)
		if b, ok := body.([]byte); ok {
			data = b
		}
		rec := f.request(t, actor, method, endpoint+query, data, 200)
		check(json.Unmarshal(rec.Body.Bytes(), &out))
		return &out
	}
	wait := func(actor, key, want string) *ent.ArchiveJob {
		t.Helper()
		stop := start()
		defer stop()
		until := time.Now().Add(20 * time.Second)
		for {
			job, err := s.Archive(ctx, actor, key)
			check(err)
			if job.State == want {
				return job
			}
			if job.State == "failed" || time.Now().After(until) {
				t.Fatalf("expected %s: %+v", want, job)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	exp := request("one", "POST", "", blob.ArchiveRequest{Operation: "export", Name: "library.zip", IDs: []string{dir.ID, skill.ID, p.ID}})
	wait("one", exp.ID, "done")
	f.request(t, "two", "GET", endpoint+"?id="+exp.ID, nil, 404)
	ticket := f.request(t, "one", "POST", endpoint+"?action=download&id="+exp.ID, nil, 200)
	var link struct{ URL string }
	check(json.Unmarshal(ticket.Body.Bytes(), &link))
	f.request(t, "one", "POST", endpoint+"?action=clear", nil, 200)
	if rows, err := s.Archives(ctx, "one", ""); err != nil || len(rows) != 0 {
		t.Fatalf("cleared export: %v, %v", rows, err)
	}
	data := f.request(t, "", "GET", link.URL, nil, 200).Body.Bytes()
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	check(err)
	paths := map[string]bool{}
	for _, file := range archive.File {
		if paths[file.Name] || !strings.HasPrefix(file.Name, "设计/") {
			t.Fatalf("duplicate or invalid entry: %s", file.Name)
		}
		paths[file.Name] = true
		r, err := file.Open()
		check(err)
		_, err = io.Copy(io.Discard, r)
		check(err)
		check(r.Close())
	}
	if !paths["设计/empty/"] || !paths["设计/规范.md"] || !paths["设计/配色/scripts/run"] {
		t.Fatal(paths)
	}
	upload := func() *ent.ArchiveJob {
		job := request("two", "POST", "", blob.ArchiveRequest{Operation: "import", Target: "root", Name: "library.zip", Size: int64(len(data))})
		query := "?id=" + url.QueryEscape(job.ID) + "&offset="
		request("two", "PUT", query+"0", data[:10])
		return request("two", "PUT", query+"10", data[10:])
	}
	imp := upload()
	wait("two", imp.ID, "done")
	find := func(name, kind string) blob.LibraryEntry {
		t.Helper()
		node, err := s.Stat(ctx, "two", "/设计/"+name)
		check(err)
		result, err := s.LibraryEntry(ctx, "two", node.ID)
		check(err)
		if result.Kind != kind {
			t.Fatalf("%s: %+v", name, result)
		}
		return result
	}
	sticker := find("收到.png", "image")
	metadata, err := s.Stat(ctx, "two", sticker.Path)
	check(err)
	if metadata.Meta["description"] != "收到啦" {
		t.Fatal(metadata.Meta)
	}
	find("ordinary.png", "image")
	find("SKILL.md", "text")
	find("配色", "skill")
	find("empty", "folder")
	imported := find("规范.md", "page")
	if imported.ID == p.ID {
		t.Fatal("import reused foreign ID")
	}
	reloaded, err := pages.GetPage(ctx, "two", imported.ID)
	check(err)
	if reloaded.Markdown != "正文" || reloaded.Description != "Guide" {
		t.Fatal(reloaded)
	}
	for _, action := range []string{"skip", "overwrite", "rename", "cancel"} {
		job := upload()
		waiting := wait("two", job.ID, "waiting")
		if waiting.Conflicts < 4 {
			t.Fatal(waiting)
		}
		names, err := s.ArchiveConflicts(ctx, "two", job.ID, "")
		check(err)
		if len(names) != int(waiting.Conflicts) {
			t.Fatal(names)
		}
		_, err = s.ChangeArchive(ctx, "two", job.ID, action)
		check(err)
		if action != "cancel" {
			wait("two", job.ID, "done")
		}
		if find("规范.md", "page").ID != imported.ID {
			t.Fatal("existing ID changed")
		}
	}
	if find("规范 (2).md", "page").ID == imported.ID {
		t.Fatal("duplicate ID")
	}
	check(s.Write(ctx, "one", "/设计/设计.ZIP", data, 0600, false, false))
	stored, err := s.Stat(ctx, "one", "/设计/设计.ZIP")
	check(err)
	var source blob.LibraryEntry
	entryResponse := f.request(t, "two", "GET", "/api/library/entry?actions=1&id="+stored.ID, nil, 200)
	check(json.Unmarshal(entryResponse.Body.Bytes(), &source))
	if !source.CanExtract {
		t.Fatal("shared editor cannot extract")
	}
	extract := request("two", "POST", "", blob.ArchiveRequest{Operation: "extract", IDs: []string{stored.ID}, Target: "root", Name: "wrong.zip", Size: 1})
	if extract.State != "queued" || extract.Target != dir.ID || extract.Name != "设计.ZIP" || extract.Bytes != int64(len(data)) {
		t.Fatalf("expected server-resolved source and destination: %+v", extract)
	}
	wait("two", extract.ID, "done")
	for _, name := range []string{"设计", "设计/规范.md", "设计/配色/scripts/run"} {
		item, err := s.LocateLibraryEntry(ctx, "two", blob.LibraryLocator{Path: "/设计/" + name, ShareID: dir.ID, RelativePath: "/" + name})
		check(err)
		if item.OwnerID != "one" || item.CreatorID != "two" {
			t.Fatalf("unexpected extracted account: %+v", item)
		}
	}
	var folders blob.LibraryPage
	res := f.request(t, "two", "GET", "/api/library/entries?category=folders&owner=shared&sort=natural", nil, 200)
	check(json.Unmarshal(res.Body.Bytes(), &folders))
	if len(folders.Entries) != 4 {
		t.Fatalf("shared folders: %+v", folders.Entries)
	}
	for _, folder := range folders.Entries {
		if folder.Kind != "folder" || folder.Name == "scripts" {
			t.Fatalf("skill member in folder results: %+v", folder)
		}
	}
	check(s.CleanArchives(ctx, time.Now().Add(48*time.Hour)))
	if _, err = s.Archive(ctx, "one", exp.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expired job: %v", err)
	}
}
