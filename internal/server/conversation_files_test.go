package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

func TestConversationFileTransferAndDeletePreference(t *testing.T) {
	fixture := testLibrary(t, 0)
	ctx, app := t.Context(), fixture.app
	app.Auth.Config.SecretsConfigKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, nil, 1, app.Log)
	chat, err := app.Agents.Create(ctx, "one", "\u6587\u4ef6\u6d4b\u8bd5", false)
	if err != nil {
		t.Fatal(err)
	}
	const name = "/mnt/conversation/fc3c6394-59f6-46b9-9f6e-053f156cbe8e/test.txt"
	const downloadRequest = `{"target":{"kind":"conversation_file","path":"` + name + `"},"purpose":"download"}`
	prepare := fixture.request(t, "one", http.MethodPost, "/api/transfers/uploads",
		[]byte(`{"target":{"kind":"conversation_upload","path":"`+name+`"},"size":5}`), http.StatusOK)
	var plan transferUploadPlan
	if err := json.Unmarshal(prepare.Body.Bytes(), &plan); err != nil || plan.Mode != "relay" || plan.Method != http.MethodPut {
		t.Fatalf("upload preparation = %+v, %v", plan, err)
	}
	fixture.request(t, "one", plan.Method, plan.URL, []byte("hello"), http.StatusNoContent)
	fixture.request(t, "one", plan.Method, plan.URL, []byte("other"), http.StatusConflict)
	fixture.request(t, "two", http.MethodPost, "/api/transfers/downloads", []byte(downloadRequest), http.StatusNotFound)
	list := func(count int) {
		t.Helper()
		result, err := app.ListConversationFiles(ctx, wikiRequest(fixture, "one", &v1.ListConversationFilesRequest{}))
		if err != nil || len(result.Msg.Files) != count {
			t.Fatalf("conversation files = %v, %v", result, err)
		}
	}
	list(0)
	db := app.Auth.DB
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		if _, err := db.LockAccount(ctx, tx, "one"); err != nil {
			return err
		}
		return app.Blobs.AttachConversationFile(ctx, tx, "one", chat.ID, chat.Title, name, name, blob.ConversationFiles)
	}); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "one", http.MethodDelete, plan.URL, nil, http.StatusForbidden)
	// The workspace transfer endpoint addresses a separate namespace.
	fixture.request(t, "one", http.MethodGet, "/api/files?path="+url.QueryEscape(name), nil, http.StatusNotFound)
	list(1)
	transfer := prepareTestDownload(t, fixture, "one", downloadRequest)
	if response := fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusOK); response.Body.String() != "hello" {
		t.Fatalf("download body = %q", response.Body.String())
	}
	deleteFiles := true
	if _, err := app.DeleteConversation(ctx, wikiRequest(fixture, "two", &v1.DeleteConversationRequest{
		Id: chat.ID, DeleteFiles: &deleteFiles,
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("different account deleted conversation: %v", err)
	}
	if _, err := app.DeleteConversation(ctx, wikiRequest(fixture, "one", &v1.DeleteConversationRequest{
		Id: chat.ID, DeleteFiles: &deleteFiles,
	})); err != nil {
		t.Fatal(err)
	}
	list(0)
	fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusNotFound)
	prefs, err := app.GetPreferences(ctx, wikiRequest(fixture, "one", &v1.GetPreferencesRequest{}))
	if err != nil || !prefs.Msg.GetPreferences().GetDeleteConversationFiles() {
		t.Fatalf("delete preference = %v, %v", prefs, err)
	}
	trash, err := app.ListTrash(ctx, wikiRequest(fixture, "one", &v1.ListTrashRequest{}))
	if err != nil || len(trash.Msg.Items) != 1 || trash.Msg.Items[0].Path != "/Conversations/test.txt" || !trash.Msg.Items[0].ConversationFile {
		t.Fatalf("conversation recycle bin = %v, %v", trash, err)
	}
	if _, err := app.RestoreTrash(ctx, wikiRequest(fixture, "one", &v1.RestoreTrashRequest{Id: trash.Msg.Items[0].Id})); err != nil {
		t.Fatal(err)
	}
	list(1)
	fixture.request(t, "", http.MethodGet, transfer.URL, nil, http.StatusOK)

	retained, err := app.Agents.Create(ctx, "one", "\u4fdd\u7559\u6587\u4ef6", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Blobs.WriteConversationFile(ctx, "one", retained.ID, retained.Title,
		"/mnt/conversation/retained/note.txt", []byte("keep"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DeleteConversation(ctx, wikiRequest(fixture, "one", &v1.DeleteConversationRequest{Id: retained.ID})); err != nil {
		t.Fatal(err)
	}
	list(2)
	prefs, err = app.GetPreferences(ctx, wikiRequest(fixture, "one", &v1.GetPreferencesRequest{}))
	if err != nil || !prefs.Msg.GetPreferences().GetDeleteConversationFiles() {
		t.Fatalf("legacy delete changed the remembered choice: %v, %v", prefs, err)
	}
	unchecked, err := app.Agents.Create(ctx, "one", "\u53d6\u6d88\u52fe\u9009", false)
	if err != nil {
		t.Fatal(err)
	}
	deleteFiles = false
	if _, err := app.DeleteConversation(ctx, wikiRequest(fixture, "one", &v1.DeleteConversationRequest{
		Id: unchecked.ID, DeleteFiles: &deleteFiles,
	})); err != nil {
		t.Fatal(err)
	}
	prefs, err = app.GetPreferences(ctx, wikiRequest(fixture, "one", &v1.GetPreferencesRequest{}))
	if err != nil || prefs.Msg.GetPreferences().GetDeleteConversationFiles() {
		t.Fatalf("unchecked delete preference was not saved: %v, %v", prefs, err)
	}
}
