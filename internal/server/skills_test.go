package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/auth"
	"clara/internal/blob"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"connectrpc.com/connect"
)

func TestSkillsStreamIsolationAndCancellation(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20, SessionTTL: time.Hour}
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
}

func TestSkillHeaders(t *testing.T) {
	for _, tt := range []struct{ body, name, description string }{
		{"+++\nname = 'TOML'\ndescription = 'description'\n+++\n", "TOML", "description"},
		{"\ufeff---\r\nname: YAML\r\ndescription: \u4e2d\u6587\r\n---\r\n", "YAML", "\u4e2d\u6587"},
		{"plain markdown", "fallback", ""},
		{"---\nname: [invalid\n---", "fallback", ""},
		{"---\nname: " + strings.Repeat("x", 9000) + "\n---", "fallback", ""},
	} {
		skill := &v1.Skill{Name: "fallback"}
		readSkillHeader([]byte(tt.body), skill)
		if skill.Name != tt.name || skill.Description != tt.description {
			t.Fatalf("header: %+v", skill)
		}
	}
}
