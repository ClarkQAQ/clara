package library_test

import (
	"context"
	"encoding/json"
	"image"
	"strings"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
)

func TestAgentCreatesLibraryEntriesInProject(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	s.Knowledge = knowledge.New(s.DB, s.Blobs)
	project := agenttest.TestProject(t, s, "launch")
	chat, err := s.Conversations.CreateInProject(ctx, "one", "", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	folder, err := s.Blobs.Stat(ctx, "one", "/project-"+project.ID)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.WriteInputImage(t, s, folder.Path+"/source.png", image.Pt(2, 2))
	source, err := s.Blobs.Read(ctx, "one", folder.Path+"/source.png")
	if err != nil {
		t.Fatal(err)
	}

	steps := []struct{ tool, name, content, docType string }{
		{"write", "brief/SKILL.md", "---\ntype: skill\ntitle: brief\ndescription: Prepare a brief\n---\nSummarize the launch.", "skill"},
		{"clara__library__copy", "atlas.png", string(source), ""},
		{"write", "Atlas 发布流程.md", "---\ntype: page\n---\n# Atlas launch\n\nReview the release.\n", "page"},
		{"write", "atlas.md", "---\ntype: memory\n---\nAtlas launches on Fridays.", "memory"},
	}
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": "AGENTS.md"}), nil
		}
		step--
		if step > 1 {
			_ = agenttest.MemoryToolResult(t, call, steps[step-2].tool)
		}
		if step > len(steps) {
			return agenttest.ResidentTextStream("Done."), nil
		}
		tc := steps[step-1]
		args := map[string]any{"path": tc.name, "content": tc.content}
		if tc.tool == "clara__library__copy" {
			args = map[string]any{"from": "source.png", "to": tc.name}
		}
		return agenttest.KnowledgeFixtureCall(t, tc.tool, args), nil
	}}
	agenttest.SubmitTest(t, s, chat.ID, "Create project files", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	for _, tc := range steps {
		name := folder.Path + "/" + tc.name
		body, err := s.Blobs.Read(ctx, "one", name)
		want := tc.content
		if tc.docType != "" {
			want = want[strings.LastIndex(want, "---\n")+4:]
		}
		if err != nil || !strings.HasSuffix(string(body), want) {
			t.Fatalf("file %s: %q %v", name, body, err)
		}
		if tc.docType == "" {
			continue
		}
		files := agentfs.Files{Store: s.Blobs, Account: "one"}
		result, err := files.Tools().Search().Run(ctx, model.ToolCall{Input: host.PromptJSON(map[string]string{"path": "/mnt" + folder.Path, "type": tc.docType})})
		var page struct{ Hits []struct{ Path, Type string } }
		if err != nil || result.IsError || json.Unmarshal([]byte(result.Content), &page) != nil || len(page.Hits) != 1 || page.Hits[0].Type != tc.docType {
			t.Fatalf("search %s: %s %v", tc.docType, result.Content, err)
		}
		expected := (agentfs.Target{Scheme: "local", Path: agentfs.ProjectPath(strings.TrimSuffix(name, "/SKILL.md"))}).String()
		if page.Hits[0].Path != expected {
			t.Fatalf("got %q, want %q", page.Hits[0].Path, expected)
		}
	}
}
