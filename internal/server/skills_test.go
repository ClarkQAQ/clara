package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	auth "clara/internal/selected/account/cloud"
	sharing "clara/internal/selected/sharing/cloud"
	blob "clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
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
	pack, err := store.CreateLibraryNode(ctx, "one", "folder", "Writing", "root")
	if err != nil {
		t.Fatal(err)
	}
	skillsStore := store.Scope(blob.Space)
	for i := range 73 {
		name := fmt.Sprintf("/Writing/skill-%03d/SKILL.md", i)
		body := fmt.Sprintf("---\nname: \u6280\u80fd %d\ndescription: >-\n  \u7b2c\u4e00\u884c\n  \u7b2c\u4e8c\u884c\n---\n\u5185\u5bb9", i)
		if _, err := store.CreateSkill(ctx, "one", pack.ID, path.Base(path.Dir(name)), []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := skillsStore.Write(ctx, "one", "/Writing/nested/child/SKILL.md", []byte("hidden"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/outside/SKILL.md", []byte("hidden"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	app := &Server{Context: Context{Auth: auth.Service{DB: database, Config: cfg}, Blobs: store, Log: slog.Default()}}
	_, handler := cloudv1connect.NewCloudServiceHandler(app.endpoints())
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
		if account == "one" && (len(skills) != 73 || batches != 3 || skills[0].Description != "\u7b2c\u4e00\u884c \u7b2c\u4e8c\u884c" || skills[72].Name != "skill-072") {
			t.Fatalf("incomplete stream: %d skills, %d batches", len(skills), batches)
		}
		for i, skill := range skills {
			if skill.Path != fmt.Sprintf("/mnt/Writing/skill-%03d/SKILL.md", i) {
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
	err = app.endpoints().StreamSkills(canceled, "one", func([]*v1.Skill) error {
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
		if skill.EntryId == "" || skill.Name != fmt.Sprintf("skill-%03d", i) {
			t.Fatalf("skill %d = %v", i, skill)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	batches := 0
	err = app.endpoints().StreamSkillPage(canceled, "one", &v1.ListSkillsRequest{Query: "第一行 第二行", Limit: 20}, func(frame *v1.ListSkillsResponse) error {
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
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db).app
		if _, err := app.Blobs.CreateLibraryNode(ctx, "one", "folder", "Tools", "root"); err != nil {
			t.Fatal(err)
		}
		store := app.Blobs.Scope(blob.Space)
		for _, item := range []struct{ file, body string }{
			{"one/SKILL.md", "---\nname: stale\ndescription: Find One\n---"},
			{"two/SKILL.md", "---\nname: stale\ndescription: Find Two\n---"},
			{"three/SKILL.md", "---\nname: stale\ndescription: Find Three\n---"},
			{"extra/SKILL.md", "Find in body only"},
			{"find-missing/notes", "Missing manifest"},
			{"Four/SKILL.md", "---\nname: stale\ndescription: \"\\u0046ind Four\"\n---"},
			{"four/SKILL.md", "plain markdown"},
		} {
			if strings.HasPrefix(item.body, "---") {
				folder, err := store.Stat(ctx, "one", "/Tools")
				if err != nil {
					t.Fatal(err)
				}
				if _, err = app.Blobs.CreateSkill(ctx, "one", folder.ID, path.Dir(item.file), []byte(item.body)); err != nil {
					t.Fatal(err)
				}
				continue
			}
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
		if err := app.endpoints().StreamSkillPage(ctx, "one", req, send); err != nil {
			t.Fatal(err)
		}
		var first []*v1.Skill
		for _, frame := range frames {
			first = append(first, frame.Skills...)
		}
		if len(first) != 3 || frames[len(frames)-1].NextCursor == "" {
			t.Fatalf("missing matches or continuation: %v", frames)
		}
		req.Cursor = frames[len(frames)-1].NextCursor
		frames = nil
		if err := app.endpoints().StreamSkillPage(ctx, "one", req, send); err != nil {
			t.Fatal(err)
		}
		if len(frames) != 1 || frames[0].NextCursor != "" || len(frames[0].Skills) != 1 ||
			frames[0].Skills[0].Name != "Four" || frames[0].Skills[0].Path != "/mnt/Tools/Four/SKILL.md" {
			t.Fatalf("escaped name after filtered rows: %v", frames)
		}
	})
}

func TestSkillPageMetadataAndSharing(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db).app
		store := app.Blobs.Scope(blob.Space)
		var sharedID string
		for _, actor := range []string{"one", "two"} {
			pack, err := app.Blobs.CreateLibraryNode(ctx, actor, "folder", "Writing", "root")
			if err != nil {
				t.Fatal(err)
			}
			if actor == "one" {
				sharedID = pack.ID
			}
			body := "---\nname: Review\ntitle: Proofreader\ntags: [稿件, Quality]\ndescription: >-\n  中文\n  校对 " + actor + "\n---\nbody-only"
			if _, err := app.Blobs.CreateSkill(ctx, actor, pack.ID, "draft", []byte(body)); err != nil {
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
			err := app.endpoints().StreamSkillPage(ctx, "two", &v1.ListSkillsRequest{Query: query, Limit: 20}, func(frame *v1.ListSkillsResponse) error {
				items = append(items, frame.Skills...)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return items
		}
		invite := sharefixture.Create(t, ctx, app.Blobs, "one", sharing.ShareTarget{EntryID: sharedID}, blob.ShareViewer)
		if items := find(""); len(items) != 1 || items[0].Path != "/mnt/Writing/draft/SKILL.md" {
			t.Fatalf("pending share: %v", items)
		}
		sharefixture.Accept(t, ctx, app.Blobs, "two", invite)
		for _, term := range []string{"", "中文 校", "RITIN", "draft", "稿件", "QUAl"} {
			items := find(term)
			if len(items) != 2 || items[0].EntryId == items[1].EntryId || items[0].Name != "draft" || items[1].Name != "draft" ||
				items[0].Path != "/shared/"+sharedID+"/draft/SKILL.md" || items[1].Path != "/mnt/Writing/draft/SKILL.md" {
				t.Fatalf("same-named skills for %q: %v", term, items)
			}
		}
		for _, term := range []string{"body-only", "Review", "Proofreader", "tags", "description"} {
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
	if _, err := app.Blobs.CreateLibraryNode(ctx, "one", "folder", "Tools", "root"); err != nil {
		t.Fatal(err)
	}
	store := app.Blobs.Scope(blob.Space)
	for _, tt := range []struct{ body, name, description string }{
		{"+++\nname = 'TOML'\ndescription = 'description'\n+++\n", "fallback", "description"},
		{"---\nname: Review\ndescription: Edit\ntags: invalid\n---\nText", "fallback", "Edit"},
		{"\ufeff---\r\nname: YAML\r\ndescription: \u4e2d\u6587\r\n---\r\n", "fallback", "\u4e2d\u6587"},
		{"---\nname: Large\n---\n" + strings.Repeat("a", 512<<10), "fallback", ""},
		{"plain markdown", "", ""},
		{"---\nname: [invalid\n---", "", ""},
		{"---\nname: " + strings.Repeat("x", 9000) + "\n---", "fallback", ""},
	} {
		if _, err := store.Stat(ctx, "one", "/Tools/fallback"); err != nil {
			folder, err := store.Stat(ctx, "one", "/Tools")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = app.Blobs.CreateLibrarySkill(ctx, "one", folder.ID, "fallback"); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.Write(ctx, "one", "/Tools/fallback/SKILL.md", []byte(tt.body), 0600, true, true); err != nil {
			t.Fatal(err)
		}
		items, _, err := app.Blobs.SkillCandidates(ctx, "one", "", 0, 1)
		if tt.name == "" && err == nil && len(items) == 0 {
			continue
		}
		if err != nil || len(items) != 1 || items[0].Name != tt.name || items[0].Description != tt.description {
			t.Fatalf("header: %+v, %v", items, err)
		}
	}
}
