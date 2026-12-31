package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	ent "clara/ent/cloud"
	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/chat/cloud/api"
	chatlog "clara/internal/selected/chat/cloud/history"
	blob "clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/api"
	"connectrpc.com/connect"
)

func TestConversationFileTransferAndDeletePreference(t *testing.T) {
	fixture := testLibrary(t, 0)
	ctx, app := t.Context(), fixture.app
	app.Auth.Config.SecretsConfigKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, nil, 1, app.Log).Services
	chat, err := app.Agents.Conversations.Create(ctx, "one", "\u6587\u4ef6\u6d4b\u8bd5", false)
	if err != nil {
		t.Fatal(err)
	}
	const requestPath = "/files/fc3c6394-59f6-46b9-9f6e-053f156cbe8e/test.txt"

	prepare := fixture.request(t, "one", http.MethodPost, "/api/transfers/uploads",
		[]byte(`{"target":{"kind":"conversation_upload","path":"`+requestPath+`"},"size":5}`), http.StatusOK)
	var plan storageapi.TransferUploadPlan
	if err := json.Unmarshal(prepare.Body.Bytes(), &plan); err != nil || plan.Mode != "relay" || plan.Method != http.MethodPut {
		t.Fatalf("upload preparation = %+v, %v", plan, err)
	}
	uploaded := fixture.request(t, "one", plan.Method, plan.URL, []byte("hello"), http.StatusOK)
	var node blob.ChatFile
	if err := json.Unmarshal(uploaded.Body.Bytes(), &node); err != nil || !blob.ValidFileID(node.ID) || blob.ChatFileID(node.Path) != node.ID {
		t.Fatalf("invalid upload: %v %v", node, err)
	}
	oldID, err := blob.ResolveFileID(ctx, app.Auth.DB.Client, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldPath := fmt.Sprintf("/files/%d/%s", oldID, node.Name)
	fixture.request(t, "one", http.MethodGet, fmt.Sprintf("/api/library/references?id=%d", oldID), nil, http.StatusBadRequest)
	fixture.request(t, "one", http.MethodGet, fmt.Sprintf("/api/library/entry?id=%d", oldID), nil, http.StatusBadRequest)
	fixture.request(t, "one", http.MethodPost, "/api/transfers/downloads",
		fmt.Appendf(nil, `{"target":{"kind":"conversation_file","path":%q},"purpose":"download"}`, oldPath), http.StatusBadRequest)
	if attachment := chatapi.AsFileAttachment(&chatlog.MessageAttachment{Path: node.Path, Name: node.Name}); attachment.GetFileId() != node.ID {
		t.Fatalf("RPC file ID = %q, want %q", attachment.GetFileId(), node.ID)
	}
	downloadRequest := fmt.Sprintf(`{"target":{"kind":"conversation_file","path":%q},"purpose":"download"}`, node.Path)
	fixture.request(t, "one", plan.Method, plan.URL, []byte("other"), http.StatusPreconditionFailed)
	fixture.request(t, "two", http.MethodPost, "/api/transfers/downloads", []byte(downloadRequest), http.StatusNotFound)
	references := func(count int) {
		t.Helper()
		rows, err := app.Blobs.ChatFileConversations(ctx, "one", blob.ChatFileID(node.Path))
		if err != nil || len(rows) != count {
			t.Fatalf("file references = %v, %v", rows, err)
		}
	}
	db := app.Auth.DB
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		if _, err := db.LockAccount(ctx, tx, "one"); err != nil {
			return err
		}
		_, err := app.Blobs.ReferenceChatFile(ctx, tx, chat, blob.Space, node.Path, "submission")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "one", http.MethodDelete, "/api/transfers/conversation-upload?path="+url.QueryEscape(node.Path), nil, http.StatusNoContent)
	fixture.request(t, "one", http.MethodGet, "/api/files?path="+url.QueryEscape(blob.DefaultChatFolder+"/test.txt"), nil, http.StatusOK)
	references(1)
	fixture.request(t, "one", http.MethodGet, "/api/library/references?id="+node.ID, nil, http.StatusOK)
	transfer := prepareTestDownload(t, fixture, "one", downloadRequest)
	if response := fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusOK); response.Body.String() != "hello" {
		t.Fatalf("download body = %q", response.Body.String())
	}
	deleteFiles := true
	if _, err := app.endpoints().DeleteConversation(ctx, wikiRequest(fixture, "two", &v1.DeleteConversationRequest{
		Id: chat.ID, DeleteFiles: &deleteFiles,
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("different account deleted conversation: %v", err)
	}
	if _, err := app.endpoints().DeleteConversation(ctx, wikiRequest(fixture, "one", &v1.DeleteConversationRequest{
		Id: chat.ID, DeleteFiles: &deleteFiles,
	})); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusNotFound)
	prefs, err := app.endpoints().GetPreferences(ctx, wikiRequest(fixture, "one", &v1.GetPreferencesRequest{}))
	if err != nil || !prefs.Msg.GetPreferences().GetDeleteConversationFiles() {
		t.Fatalf("delete preference = %v, %v", prefs, err)
	}
	trash, err := app.endpoints().ListTrash(ctx, wikiRequest(fixture, "one", &v1.ListTrashRequest{}))
	if err != nil || len(trash.Msg.Items) != 1 || trash.Msg.Items[0].Path != blob.DefaultChatFolder+"/test.txt" {
		t.Fatalf("conversation recycle bin = %v, %v", trash, err)
	}
	if _, err := app.endpoints().RestoreTrash(ctx, wikiRequest(fixture, "one", &v1.RestoreTrashRequest{Id: trash.Msg.Items[0].Id})); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "one", http.MethodGet, "/api/files?path="+url.QueryEscape(blob.DefaultChatFolder+"/test.txt"), nil, http.StatusOK)

	retained, err := app.Agents.Conversations.Create(ctx, "one", "\u4fdd\u7559\u6587\u4ef6", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Blobs.CreateChatOutput(ctx, "one", retained.ID, "note.txt", []byte("keep"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.endpoints().DeleteConversation(ctx, wikiRequest(fixture, "one", &v1.DeleteConversationRequest{Id: retained.ID})); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "one", http.MethodGet, "/api/files?path="+url.QueryEscape(blob.DefaultChatFolder+"/note.txt"), nil, http.StatusOK)
	prefs, err = app.endpoints().GetPreferences(ctx, wikiRequest(fixture, "one", &v1.GetPreferencesRequest{}))
	if err != nil || !prefs.Msg.GetPreferences().GetDeleteConversationFiles() {
		t.Fatalf("legacy delete changed the remembered choice: %v, %v", prefs, err)
	}
	unchecked, err := app.Agents.Conversations.Create(ctx, "one", "\u53d6\u6d88\u52fe\u9009", false)
	if err != nil {
		t.Fatal(err)
	}
	deleteFiles = false
	if _, err := app.endpoints().DeleteConversation(ctx, wikiRequest(fixture, "one", &v1.DeleteConversationRequest{
		Id: unchecked.ID, DeleteFiles: &deleteFiles,
	})); err != nil {
		t.Fatal(err)
	}
	prefs, err = app.endpoints().GetPreferences(ctx, wikiRequest(fixture, "one", &v1.GetPreferencesRequest{}))
	if err != nil || prefs.Msg.GetPreferences().GetDeleteConversationFiles() {
		t.Fatalf("unchecked delete preference was not saved: %v, %v", prefs, err)
	}
}
