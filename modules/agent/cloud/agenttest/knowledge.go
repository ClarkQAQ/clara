package agenttest

import (
	"encoding/json"
	"testing"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/pkg/model"
)

func TestKnowledge(t *testing.T, body string) (*agent.Service, blob.LibraryEntry, knowledge.Page) {
	t.Helper()
	s := New(t)
	space, page := CreateTestKnowledge(t, s, body)
	return s, space, page
}

func CreateTestKnowledge(t *testing.T, s *agent.Service, body string) (blob.LibraryEntry, knowledge.Page) {
	t.Helper()
	s.Knowledge = knowledge.New(s.DB, s.Blobs)
	space, err := s.Blobs.CreateLibraryNode(t.Context(), "one", "folder", "\u56e2\u961f\u624b\u518c", "root")
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.Knowledge.CreatePage(t.Context(), "one", knowledge.CreatePageInput{ParentID: space.ID, Title: "Atlas \u53d1\u5e03\u6d41\u7a0b", Markdown: body})
	if err != nil {
		t.Fatal(err)
	}
	return space, page
}

func KnowledgeFixtureCall(t *testing.T, name string, input map[string]any, prefix ...model.StreamPart) model.StreamResponse {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return ResidentPartsStream(append(prefix,
		FixtureToolCall(name+"-fixture", name, string(raw)),
		model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
	)...)
}

func TestPageChatMeta(pageID string) json.RawMessage {
	meta, _ := json.Marshal(map[string]any{"context": map[string]string{"kind": "knowledge", "pageId": pageID}})
	return meta
}
