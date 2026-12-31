package server

import (
	"log/slog"
	"strings"
	"testing"

	"clara/ent/cloud/message"
	"clara/ent/cloud/submission"
	"clara/internal/apperror"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/chat/cloud/api"
	knowledge "clara/internal/selected/knowledge/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestInlineComposerLifecycle(t *testing.T) {
	ctx := t.Context()
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Knowledge = knowledge.New(app.Auth.DB, app.Blobs)
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, demo.Fixture{}, 1, slog.Default()).Services
	app.Agents.Knowledge = app.Knowledge
	space, err := app.Blobs.CreateLibraryNode(ctx, "one", "folder", "Manuals", "root")
	if err != nil {
		t.Fatal(err)
	}
	page, err := app.Knowledge.CreatePage(ctx, "one", knowledge.CreatePageInput{ParentID: space.ID, Title: "Checklist"})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := app.Agents.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	skill := &v1.Skill{Name: "Review", Path: "/mnt/Writing/review/SKILL.md", EntryId: "entry", Description: "Review a draft"}
	mention := &v1.ComposerPart{Value: &v1.ComposerPart_Skill{Skill: skill}}
	wiki := &v1.ComposerPart{Value: &v1.ComposerPart_Wiki{Wiki: &v1.ComposerWiki{
		PageId: page.ID, Title: page.Title, Description: "Release steps",
	}}}
	text := func(value string) *v1.ComposerPart {
		return &v1.ComposerPart{Value: &v1.ComposerPart_Text{Text: value}}
	}
	content := &v1.ComposerContent{Parts: []*v1.ComposerPart{text("📝 请"), mention, wiki, text("\n"), wiki, mention, text("。")}}
	const draft = "📝 请ReviewChecklist\nChecklistReview。"
	input := &v1.SendMessageRequest{Id: chat.ID, Text: "ignored", RequestId: "compose", ComposerContent: content,
		Skills: []*v1.ComposerSkill{{Name: "stale"}}, KnowledgeReferences: []*v1.KnowledgeReference{{PageId: "stale"}}}
	first, err := app.endpoints().SendMessage(ctx, wikiRequest(fixture, "one", input))
	if err != nil {
		t.Fatal(err)
	}
	input.Text = draft
	if retry, err := app.endpoints().SendMessage(ctx, wikiRequest(fixture, "one", input)); err != nil || retry.Msg.MessageId != first.Msg.MessageId {
		t.Fatalf("retry with identical parts: %v, %v", retry, err)
	}
	snapshot := func() *v1.GetTimelineResponse {
		t.Helper()
		result, err := app.endpoints().GetTimeline(ctx, wikiRequest(fixture, "one", &v1.GetTimelineRequest{Id: chat.ID}))
		if err != nil {
			t.Fatal(err)
		}
		return result.Msg
	}
	latest := snapshot()
	if latest.Title != "📝 请ReviewChecklist" || len(latest.Messages) != 1 || latest.Messages[0].Text != draft || len(latest.Messages[0].KnowledgeReferences) != 1 ||
		!proto.Equal(latest.Messages[0].ComposerContent, content) || !proto.Equal(latest.GetEditableInput().GetComposerContent(), content) {
		t.Fatalf("inline timeline: %v", latest)
	}
	search, err := app.endpoints().SearchMessages(ctx, wikiRequest(fixture, "one", &v1.SearchMessagesRequest{Term: "ChecklistReview"}))
	if err != nil || len(search.Msg.Hits) != 1 || search.Msg.Hits[0].Message.Text != draft || !proto.Equal(search.Msg.Hits[0].Message.ComposerContent, content) {
		t.Fatalf("inline search: %v, %v", search, err)
	}
	if err := app.Agents.Conversations.Stop(ctx, "one", chat.ID, false, first.Msg.TurnId); err != nil {
		t.Fatal(err)
	}
	queue := snapshot().Queue.Messages
	if len(queue) != 1 || queue[0].Draft != draft || !proto.Equal(queue[0].ComposerContent, content) ||
		len(queue[0].Skills) != 1 || len(queue[0].KnowledgeReferences) != 1 || strings.Count(queue[0].Text, skill.Path) != 1 {
		t.Fatalf("queue with repeated references: %v", queue)
	}
	edited := &v1.ComposerContent{Parts: []*v1.ComposerPart{text("No references")}}
	_, err = app.endpoints().RegenerateReply(ctx, wikiRequest(fixture, "one", &v1.RegenerateReplyRequest{
		Id: chat.ID, Target: &v1.RegenerateReplyRequest_TurnId{TurnId: first.Msg.TurnId},
		Edit: &v1.TurnInputEdit{MessageId: first.Msg.MessageId, Text: "ignored", ComposerContent: edited},
	}))
	if err != nil {
		t.Fatal(err)
	}
	latest = snapshot()
	item, err := app.Auth.DB.Submission.Query().Where(submission.KeyEQ(first.Msg.MessageId)).Only(ctx)
	if err != nil || item.Body != "No references" || string(item.Skills) != "[]" || len(latest.Messages[0].KnowledgeReferences) != 0 ||
		!proto.Equal(latest.Messages[0].ComposerContent, edited) || !proto.Equal(latest.GetEditableInput().GetComposerContent(), edited) {
		t.Fatalf("edit did not replace all references: %v, %v, %v", item, latest, err)
	}
	resident, err := app.endpoints().GetClara(ctx, wikiRequest(fixture, "one", &v1.GetClaraRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	id := resident.Msg.Presentation.Id
	wikiOnly := &v1.ComposerContent{Parts: []*v1.ComposerPart{wiki}}
	if _, err := app.endpoints().SendClaraMessage(ctx, wikiRequest(fixture, "one", &v1.SendClaraMessageRequest{Id: id, ComposerContent: wikiOnly})); err != nil {
		t.Fatal(err)
	}
	clara, err := app.endpoints().GetClaraTimeline(ctx, wikiRequest(fixture, "one", &v1.GetClaraTimelineRequest{Id: id}))
	if err != nil || len(clara.Msg.Messages) != 1 || clara.Msg.Messages[0].Text != page.Title || !proto.Equal(clara.Msg.Messages[0].ComposerContent, wikiOnly) {
		t.Fatalf("Clara Wiki-only message: %v, %v", clara, err)
	}
}

func TestConversationReferenceLifecycle(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db)
		app := f.app
		app.Agents = agent.New(db, app.Blobs, nil, demo.Fixture{}, 1, slog.Default()).Services
		current, err := app.Agents.Conversations.Create(ctx, "one", "Current", false)
		if err != nil {
			t.Fatal(err)
		}
		source, err := app.Agents.Conversations.Create(ctx, "one", "Notes", false)
		if err != nil {
			t.Fatal(err)
		}
		foreign, err := app.Agents.Conversations.Create(ctx, "two", "Other", false)
		if err != nil {
			t.Fatal(err)
		}
		temp, err := app.Agents.Conversations.CreateTemporaryConversation(ctx, "one", "Private", "")
		if err != nil {
			t.Fatal(err)
		}
		mention := func(id string) *v1.ComposerPart {
			return &v1.ComposerPart{Value: &v1.ComposerPart_Chat{Chat: &v1.ComposerChat{ConversationId: id, Title: source.Title}}}
		}
		unavailable := func(err error) {
			t.Helper()
			detail, ok := apperror.Details(err)
			if !ok || detail.Reason != "conversation_reference_unavailable" || connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("unexpected reference error: %v (%+v)", err, detail)
			}
		}
		for _, id := range []string{"", "deleted", current.ID, foreign.ID, temp.ID} {
			_, err := app.endpoints().SendMessage(ctx, wikiRequest(f, "one", &v1.SendMessageRequest{
				Id: current.ID, ComposerContent: &v1.ComposerContent{Parts: []*v1.ComposerPart{mention(source.ID), mention(id)}},
			}))
			unavailable(err)
		}
		content := &v1.ComposerContent{Parts: []*v1.ComposerPart{mention(source.ID), {Value: &v1.ComposerPart_Text{Text: " + "}}, mention(source.ID)}}
		_, err = app.endpoints().SendMessage(ctx, wikiRequest(f, "one", &v1.SendMessageRequest{Id: temp.ID, ComposerContent: content}))
		unavailable(err)
		if n, err := db.Submission.Query().Count(ctx); err != nil || n != 0 {
			t.Fatalf("invalid submissions persisted: %d, %v", n, err)
		}
		input := &v1.SendMessageRequest{Id: current.ID, RequestId: "chat-ref", ComposerContent: content}
		sent, err := app.endpoints().SendMessage(ctx, wikiRequest(f, "one", input))
		if err != nil {
			t.Fatal(err)
		}
		key := sent.Msg.MessageId
		row, err := db.Message.Query().Where(message.KeyEQ(key)).Only(ctx)
		if err != nil || row.Body != "Notes + Notes" || !proto.Equal(chatapi.AsComposerContent(row.ComposerContent), content) {
			t.Fatalf("stored content: %v, %v", row, err)
		}
		snapshot, err := app.endpoints().GetTimeline(ctx, wikiRequest(f, "one", &v1.GetTimelineRequest{Id: current.ID}))
		if err != nil || len(snapshot.Msg.Messages) != 1 || snapshot.Msg.Messages[0].Text != row.Body ||
			!proto.Equal(snapshot.Msg.Messages[0].ComposerContent, content) || !proto.Equal(snapshot.Msg.GetEditableInput().GetComposerContent(), content) {
			t.Fatalf("timeline and editor: %v, %v", snapshot, err)
		}
		if err := app.Agents.Conversations.DeleteConversation(ctx, "one", source.ID, nil); err != nil {
			t.Fatal(err)
		}
		if retry, err := app.endpoints().SendMessage(ctx, wikiRequest(f, "one", input)); err != nil || retry.Msg.MessageId != key {
			t.Fatalf("retrying an accepted submission: %v, %v", retry, err)
		}
		edit := &v1.RegenerateReplyRequest{
			Id: current.ID, Target: &v1.RegenerateReplyRequest_TurnId{TurnId: sent.Msg.TurnId},
			Edit: &v1.TurnInputEdit{MessageId: key, RequestId: "edit-chat-ref", ComposerContent: content},
		}
		_, err = app.endpoints().RegenerateReply(ctx, wikiRequest(f, "one", edit))
		unavailable(err)
		edit.Edit.ComposerContent = &v1.ComposerContent{Parts: []*v1.ComposerPart{{Value: &v1.ComposerPart_Text{Text: "Removed"}}}}
		if _, err := app.endpoints().RegenerateReply(ctx, wikiRequest(f, "one", edit)); err != nil {
			t.Fatal(err)
		}
		row, err = db.Message.Query().Where(message.KeyEQ(key)).Only(ctx)
		if err != nil || row.Body != "Removed" || !proto.Equal(chatapi.AsComposerContent(row.ComposerContent), edit.Edit.ComposerContent) {
			t.Fatalf("edited reference: %v, %v", row, err)
		}
	})
}
