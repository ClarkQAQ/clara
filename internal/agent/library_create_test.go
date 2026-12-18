package agent

import (
	"context"
	"encoding/json"
	"image"
	"strings"
	"testing"

	"clara/internal/agentfs"
	"clara/internal/knowledge"
	"clara/pkg/model"
)

func TestAgentCreatesLibraryEntriesInProject(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.Knowledge = knowledge.New(s.DB, s.Blobs)
	project := testProject(t, s, "launch")
	chat, err := s.CreateInProject(ctx, "one", "", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	folder, err := s.Blobs.Stat(ctx, "one", "/project-"+project.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeInputImage(t, s, folder.Path+"/source.png", image.Pt(2, 2))
	source, err := s.Blobs.Read(ctx, "one", folder.Path+"/source.png")
	if err != nil {
		t.Fatal(err)
	}

	type receipt struct {
		ID, Kind, Path, URL string
		EntryKind           string `json:"entry_kind"`
		SpaceID             string `json:"space_id"`
		PageID              string `json:"page_id"`
	}
	created := map[string]receipt{"project": {ID: folder.ID, Path: agentfs.DefaultCwd}}
	steps := []struct{ tool, kind, parent, name, content string }{
		{"mkdir", "skill_pack", "project", "Atlas skills", ""},
		{"mkdir", "sticker_pack", "project", "Atlas stickers", ""},
		{"mkdir", "space", "project", "Atlas 手册", ""},
		{"write", "skill", "skill_pack", "brief/SKILL.md", "---\nname: Atlas brief\ndescription: Prepare a brief\n---\nSummarize the launch."},
		{"copy", "sticker", "sticker_pack", "atlas.png", string(source)},
		{"write", "page", "space", "pages/Atlas 发布流程", "# Atlas launch\n\nReview the release.\n"},
		{"write", "memory", "project", "atlas.md", "Atlas launches on Fridays."},
	}
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step > 1 {
			kind := steps[step-2].kind
			raw := memoryToolResult(t, call, kind)
			var result receipt
			if err := json.Unmarshal([]byte(raw), &result); err != nil || result.EntryKind != kind || !strings.HasPrefix(result.Path, "local:///mnt/") {
				t.Fatalf("%s receipt: %s, %v", kind, raw, err)
			}
			created[kind] = result
		}
		if step > len(steps) {
			return residentTextStream("Created the project resources."), nil
		}
		next := steps[step-1]
		target := created[next.parent].Path + "/" + next.name
		args := map[string]string{"kind": next.kind, "path": target}
		switch next.tool {
		case "write":
			args["content"] = next.content
		case "copy":
			args = map[string]string{"kind": next.kind, "from": "/mnt/space/source.png", "to": target}
		}
		return residentPartsStream(
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: next.kind + "-fixture", ToolCallName: next.tool, ToolCallInput: promptJSON(args)},
			model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
		), nil
	}}
	submitTest(t, s, chat.ID, "Create the project resources.", "steer")
	j := nextJob(t, s, chat.ID)
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	j.project = &projectWorkspace{SidebarGroup: project, root: folder.Path}
	files := s.workspaceNamespace(j)
	search := s.runWorkspaceFiles(j, nil).Tools().Search()
	for _, tc := range steps {
		got := created[tc.kind]
		node, err := s.Blobs.LibraryEntry(ctx, "one", got.ID)
		if err != nil || node.Kind != tc.kind || node.ParentID != created[tc.parent].ID || node.SpaceID != got.SpaceID || node.PageID != got.PageID {
			t.Fatalf("%s library node: %+v, receipt: %+v, %v", tc.kind, node, got, err)
		}
		target, err := agentfs.Resolve(got.Path, "")
		if err != nil {
			t.Fatal(err)
		}
		entry, err := files.Stat(ctx, target.Path)
		if err != nil || entry.ID != node.ID || entry.Mode.IsDir() != (got.Kind == "directory") || entry.Mode.IsRegular() != (got.Kind == "file") {
			t.Fatalf("stat %s: %+v, %v", got.Path, entry, err)
		}
		if node.SpaceID != "" && (got.URL != entry.Meta["url"] || node.Name != strings.TrimPrefix(tc.name, "pages/")) {
			t.Fatalf("wiki metadata: %+v, %+v", node, got)
		}
		if tc.content != "" {
			name := target.Path
			if tc.kind == "skill" {
				name += "/SKILL.md"
			}
			body, err := files.Read(ctx, name)
			if err != nil || !strings.HasSuffix(string(body), tc.content) {
				t.Fatalf("read %s: %q, %v", name, body, err)
			}
		}
		input := promptJSON(map[string]string{"kind": tc.kind, "query": "Atlas"})
		result, err := search.Run(ctx, model.ToolCall{Name: "search", Input: input})
		var page struct{ Hits []receipt }
		want := got.Path
		if tc.kind == "space" {
			want += "/space.md"
		}
		if err != nil || result.IsError || json.Unmarshal([]byte(result.Content), &page) != nil || len(page.Hits) != 1 || page.Hits[0].EntryKind != tc.kind || page.Hits[0].Path != want {
			t.Fatalf("search %s: %s, %v", tc.kind, result.Content, err)
		}
	}
}
