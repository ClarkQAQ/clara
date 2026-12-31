package inspection_test

import (
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/inspection"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/pkg/core"
)

func TestConversationOutputsResumeAndDelete(t *testing.T) {
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	ctx := t.Context()
	body := strings.Repeat("a", 512<<10) + "末尾"
	output := inspection.Outputs{DB: s.DB, Conversation: chat.ID}
	ref, err := output.Put(ctx, body)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (inspection.Outputs{DB: s.DB, Conversation: agenttest.OrdinaryTest(t, s).ID}).Get(ctx, ref); err == nil {
		t.Fatal("unexpected cross-conversation result")
	}
	saved, err := (inspection.Outputs{DB: s.DB, Conversation: chat.ID}).Get(ctx, ref)
	if err != nil || body != saved {
		t.Fatalf("stored bytes = %d, error = %v", len(saved), err)
	}
	if tail, err := core.OutputPage(saved, ref, 512<<10, 32); err != nil || tail != "末尾" {
		t.Fatalf("tail = %q, error = %v", tail, err)
	}
	if err := s.DB.Conversation.DeleteOneID(chat.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := s.DB.ToolOutput.Query().Count(ctx); err != nil || n != 0 {
		t.Fatalf("remaining outputs = %d, error = %v", n, err)
	}
}

func TestLongAttachmentListContinuesAfterRetry(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	files := make([]chatlog.MessageAttachment, 256)
	for i := range files {
		files[i].Path = "/" + strings.Repeat("long/", 500) + string(rune(0x4e00+i))
	}
	full := chatlog.WithAttachments("", files, "")
	var delivered string
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		var err error
		delivered, err = s.Activity.AttachmentDetails(ctx, tx, chat.ID, "Attachment paths", full)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	retry, err := s.Activity.AttachmentDetails(ctx, nil, chat.ID, "Attachment paths", full)
	if err != nil || retry != delivered || !strings.Contains(retry, "return await tools.read(") {
		t.Fatalf("manifest after retry: %.200s, %v", retry, err)
	}
	ref, err := s.DB.ToolOutput.Query().OnlyID(ctx)
	if err != nil || !strings.Contains(delivered, ref) {
		t.Fatalf("ref %q: %v", ref, err)
	}
	body, err := (inspection.Outputs{DB: s.DB, Conversation: chat.ID}).Get(ctx, ref)
	if err != nil || body != full || strings.Count(body, "Attachment: ") != len(files) {
		t.Fatalf("recovered %d bytes: %v", len(body), err)
	}
}
