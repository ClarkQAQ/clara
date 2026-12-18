package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/auth"
	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/internal/testutil/sharefixture"
	"connectrpc.com/connect"
)

func TestSkillsStreamIsolationAndCancellation(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	billingfixture.Enable(t, database, 0)
	store, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@skills.test"); err != nil {
			t.Fatal(err)
		}
	}
	pack, err := store.CreatePack(ctx, "one", blob.SkillPacks, "Writing")
	if err != nil {
		t.Fatal(err)
	}
	skillsStore := store.Scope(blob.SkillPacks)
	for i := range 73 {
		name := fmt.Sprintf("/Writing/skill-%03d/SKILL.md", i)
		body := fmt.Sprintf("---\nname: \u6280\u80fd %d\ndescription: >-\n  \u7b2c\u4e00\u884c\n  \u7b2c\u4e8c\u884c\n---\n\u5185\u5bb9", i)
		if err := skillsStore.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := skillsStore.Write(ctx, "one", "/Writing/nested/child/SKILL.md", []byte("hidden"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/outside/SKILL.md", []byte("hidden"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	app := &Server{Auth: auth.Service{DB: database, Config: cfg}, Blobs: store, Log: slog.Default()}
	_, handler := cloudv1connect.NewCloudServiceHandler(app)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := cloudv1connect.NewCloudServiceClient(server.Client(), server.URL)
	for _, account := range []string{"one", "two"} {
		token, err := app.Auth.Issue(ctx, account)
		if err != nil {
			t.Fatal(err)
		}
		stream, err := client.ListSkills(ctx, preferenceRequest(&v1.ListSkillsRequest{}, token))
		if err != nil {
			t.Fatal(err)
		}
		var skills []*v1.Skill
		batches := 0
		for stream.Receive() {
			batch := stream.Msg().Skills
			if len(batch) == 0 || len(batch) > 32 {
				t.Fatalf("unbounded batch: %d", len(batch))
			}
			batches++
			skills = append(skills, batch...)
		}
		if err := stream.Err(); err != nil {
			t.Fatal(err)
		}
		stream.Close()
		if account == "two" && len(skills) != 0 {
			t.Fatal("cross-account skill leak")
		}
		if account == "one" && (len(skills) != 73 || batches != 3 || skills[0].Description != "\u7b2c\u4e00\u884c \u7b2c\u4e8c\u884c" || skills[72].Name != "\u6280\u80fd 72") {
			t.Fatalf("incomplete stream: %d skills, %d batches", len(skills), batches)
		}
		for i, skill := range skills {
			if skill.PackName != pack.Name || skill.Path != fmt.Sprintf("/mnt/skill-packs/Writing/skill-%03d/SKILL.md", i) {
				t.Fatalf("skill source = %+v", skill)
			}
		}
	}
	stream, err := client.ListSkills(ctx, connect.NewRequest(&v1.ListSkillsRequest{}))
	if err == nil {
		stream.Receive()
		err = stream.Err()
		stream.Close()
	}
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unauthenticated stream: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	batches := 0
	err = app.streamSkills(canceled, "one", func([]*v1.Skill) error {
		batches++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || batches != 1 {
		t.Fatalf("stream ignored cancellation: %v, %d", err, batches)
	}
	t.Run("paged", func(t *testing.T) { testSkillPages(t, app, client) })
}

func testSkillPages(t *testing.T, app *Server, client cloudv1connect.CloudServiceClient) {
	ctx := t.Context()
	page := func(actor string, req *v1.ListSkillsRequest) ([]*v1.Skill, string, error) {
		t.Helper()
		token, err := app.Auth.Issue(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		stream, err := client.ListSkills(ctx, preferenceRequest(req, token))
		if err != nil {
			return nil, "", err
		}
		defer stream.Close()
		var items []*v1.Skill
		var cursor string
		for stream.Receive() {
			frame := stream.Msg()
			if cursor != "" || len(frame.Skills) > 32 || len(frame.Skills) == 0 && frame.NextCursor == "" {
				t.Fatalf("invalid skill page frame: %v", frame)
			}
			items = append(items, frame.Skills...)
			cursor = frame.NextCursor
		}
		return items, cursor, stream.Err()
	}
	items, cursor, err := page("one", &v1.ListSkillsRequest{Limit: 3})
	if err != nil || len(items) != 3 || cursor == "" {
		t.Fatalf("initial page: %v, %q, %v", items, cursor, err)
	}
	for _, actor := range []string{"one", "two"} {
		query := ""
		if actor == "one" {
			query = "changed"
		}
		if _, _, err := page(actor, &v1.ListSkillsRequest{Query: query, Cursor: cursor}); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("reused cursor: %v", err)
		}
	}
	for cursor != "" && len(items) < 73 {
		more, next, err := page("one", &v1.ListSkillsRequest{Limit: 20, Cursor: cursor})
		if err != nil || len(more) != min(20, 73-len(items)) {
			t.Fatalf("page after %d skills: %v, %v", len(items), more, err)
		}
		items, cursor = append(items, more...), next
	}
	if len(items) != 73 || cursor != "" {
		t.Fatalf("incomplete pages: %d, %q", len(items), cursor)
	}
	for i, skill := range items {
		if skill.EntryId == "" || skill.Name != fmt.Sprintf("技能 %d", i) {
			t.Fatalf("skill %d = %v", i, skill)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	batches := 0
	err = app.streamSkillPage(canceled, "one", &v1.ListSkillsRequest{Query: "第一行 第二行", Limit: 20}, func(frame *v1.ListSkillsResponse) error {
		batches++
		if len(frame.Skills) == 0 || len(frame.Skills) >= 20 {
			t.Fatalf("expected a partial first batch, got %d", len(frame.Skills))
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || batches != 1 {
		t.Fatalf("paged stream ignored cancellation: %v, %d", err, batches)
	}
}

func TestSkillPageSparseMatches(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *entstore.Store) {
		ctx := t.Context()
		app := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db).app
		if _, err := app.Blobs.CreatePack(ctx, "one", blob.SkillPacks, "Tools"); err != nil {
			t.Fatal(err)
		}
		store := app.Blobs.Scope(blob.SkillPacks)
		for _, item := range []struct{ file, body string }{
			{"one/SKILL.md", "---\nname: Find One\n---"},
			{"two/SKILL.md", "---\nname: Find Two\n---"},
			{"three/SKILL.md", "---\nname: Find Three\n---"},
			{"extra/SKILL.md", "Find in body only"},
			{"find-missing/notes", "Missing manifest"},
			{"Four/SKILL.md", "---\nname: \"\\u0046ind Four\"\n---"},
			{"four/SKILL.md", "plain markdown"},
		} {
			if err := store.Write(ctx, "one", "/Tools/"+item.file, []byte(item.body), 0600, true, false); err != nil {
				t.Fatal(err)
			}
		}
		var frames []*v1.ListSkillsResponse
		send := func(frame *v1.ListSkillsResponse) error {
			frames = append(frames, frame)
			return nil
		}
		req := &v1.ListSkillsRequest{Query: "find", Limit: 3}
		if err := app.streamSkillPage(ctx, "one", req, send); err != nil {
			t.Fatal(err)
		}
		if len(frames) != 2 || len(frames[0].Skills) != 3 || frames[0].NextCursor != "" ||
			len(frames[1].Skills) != 0 || frames[1].NextCursor == "" {
			t.Fatalf("expected a data frame and a continuation frame: %v", frames)
		}
		req.Cursor = frames[1].NextCursor
		frames = nil
		if err := app.streamSkillPage(ctx, "one", req, send); err != nil {
			t.Fatal(err)
		}
		if len(frames) != 1 || frames[0].NextCursor != "" || len(frames[0].Skills) != 1 ||
			frames[0].Skills[0].Name != "Find Four" || frames[0].Skills[0].Path != "/mnt/skill-packs/Tools/Four/SKILL.md" {
			t.Fatalf("escaped name after filtered rows: %v", frames)
		}
	})
}

func TestSkillPageMetadataAndSharing(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *entstore.Store) {
		ctx := t.Context()
		app := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db).app
		store := app.Blobs.Scope(blob.SkillPacks)
		var sharedID string
		for _, actor := range []string{"one", "two"} {
			pack, err := app.Blobs.CreatePack(ctx, actor, blob.SkillPacks, "Writing")
			if err != nil {
				t.Fatal(err)
			}
			if actor == "one" {
				sharedID = pack.ID
			}
			body := "---\nname: Review\ntitle: Proofreader\ntags: [稿件, Quality]\ndescription: >-\n  中文\n  校对 " + actor + "\n---\nbody-only"
			if err := store.Write(ctx, actor, "/Writing/draft/SKILL.md", []byte(body), 0600, true, false); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"missing/notes", "nested/child/SKILL.md", "wrong/skill.md"} {
			if err := store.Write(ctx, "one", "/Writing/"+name, []byte("Review"), 0600, true, false); err != nil {
				t.Fatal(err)
			}
		}
		find := func(query string) []*v1.Skill {
			t.Helper()
			var items []*v1.Skill
			err := app.streamSkillPage(ctx, "two", &v1.ListSkillsRequest{Query: query, Limit: 20}, func(frame *v1.ListSkillsResponse) error {
				items = append(items, frame.Skills...)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return items
		}
		invite := sharefixture.Create(t, ctx, app.Blobs, "one", blob.ShareTarget{EntryID: sharedID}, blob.ShareViewer)
		if items := find(""); len(items) != 1 || items[0].Path != "/mnt/skill-packs/Writing/draft/SKILL.md" {
			t.Fatalf("pending share: %v", items)
		}
		sharefixture.Accept(t, ctx, app.Blobs, "two", invite)
		for _, term := range []string{"", " EvIe ", "中文 校", "RITIN", "draft", "proof", "稿件", "QUAl"} {
			items := find(term)
			if len(items) != 2 || items[0].EntryId == items[1].EntryId || items[0].Name != "Review" || items[1].Name != "Review" ||
				items[0].Path != "/mnt/shared/"+sharedID+"/draft/SKILL.md" || items[1].Path != "/mnt/skill-packs/Writing/draft/SKILL.md" {
				t.Fatalf("same-named skills for %q: %v", term, items)
			}
		}
		for _, term := range []string{"body-only", "tags", "description"} {
			if items := find(term); len(items) != 0 {
				t.Fatalf("non-display match for %q: %v", term, items)
			}
		}
		if err := app.Blobs.RemoveMember(ctx, "one", sharedID, "two"); err != nil {
			t.Fatal(err)
		}
		if items := find("校对 one"); len(items) != 0 {
			t.Fatalf("revoked share: %v", items)
		}
	})
}

func TestSkillHeaders(t *testing.T) {
	ctx := t.Context()
	app := testLibrary(t, 0).app
	if _, err := app.Blobs.CreatePack(ctx, "one", blob.SkillPacks, "Tools"); err != nil {
		t.Fatal(err)
	}
	store := app.Blobs.Scope(blob.SkillPacks)
	for _, tt := range []struct{ body, name, description string }{
		{"+++\nname = 'TOML'\ndescription = 'description'\n+++\n", "TOML", "description"},
		{"---\nname: Review\ndescription: Edit\ntags: invalid\n---\nText", "Review", "Edit"},
		{"\ufeff---\r\nname: YAML\r\ndescription: \u4e2d\u6587\r\n---\r\n", "YAML", "\u4e2d\u6587"},
		{"---\nname: Large\n---\n" + strings.Repeat("a", 512<<10), "Large", ""},
		{"plain markdown", "fallback", ""},
		{"---\nname: [invalid\n---", "fallback", ""},
		{"---\nname: " + strings.Repeat("x", 9000) + "\n---", "fallback", ""},
	} {
		if err := store.Write(ctx, "one", "/Tools/fallback/SKILL.md", []byte(tt.body), 0600, true, true); err != nil {
			t.Fatal(err)
		}
		items, _, err := app.Blobs.SkillCandidates(ctx, "one", "", 0, 1)
		if err != nil || len(items) != 1 || items[0].Name != tt.name || items[0].Description != tt.description {
			t.Fatalf("header: %+v, %v", items, err)
		}
	}
}
