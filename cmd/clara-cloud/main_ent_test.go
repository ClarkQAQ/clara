package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/storage/cloud"
	"clara/internal/testutil/postgresfixture"
	"connectrpc.com/connect"
)

func TestEntServerFlow(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { exerciseEntServerFlow(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { exerciseEntServerFlow(t, postgresfixture.DSN(t)) })
}

func exerciseEntServerFlow(t *testing.T, dsn string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	address := startEntTestServer(t, ctx, dsn)
	httpClient := &http.Client{}
	client := cloudv1connect.NewCloudServiceClient(httpClient, address+"/api/rpc")
	const ownerEmail = "owner@example.test"
	const visitorEmail = "visitor@example.test"
	const password = "test-flow-password"
	login := func(email string) string {
		t.Helper()
		response, err := client.Login(ctx, connect.NewRequest(&v1.LoginRequest{Email: email, Password: password}))
		if err != nil || response.Msg.GetToken() == "" {
			t.Fatalf("login returned no session: %v", err)
		}
		return response.Msg.GetToken()
	}
	registered, err := client.Register(ctx, connect.NewRequest(&v1.RegisterRequest{Email: ownerEmail, Password: password}))
	if err != nil || registered.Msg.GetToken() == "" {
		t.Fatalf("registration returned no session: %v", err)
	}
	owner := registered.Msg.GetToken()
	if _, err := client.CreateAccount(ctx, testEntRequest(owner, &v1.CreateAccountRequest{Email: visitorEmail, Password: password})); err != nil {
		t.Fatalf("administrator could not create account: %v", err)
	}
	visitor := login(visitorEmail)
	instructions := []struct {
		path  string
		scope blob.Scope
	}{
		{"/api/library/instructions", blob.Instructions},
		{"/api/library/resident-instructions", blob.ResidentInstructions},
	}
	for _, file := range instructions {
		endpoint := address + file.path
		body, revision := requestEntInstructions(t, ctx, httpClient, endpoint, owner, http.MethodGet, "", http.StatusOK)
		if body == "" || body != blob.DefaultInstructions(file.scope) || strings.Contains(body, "## Unrestricted local execution mode") || revision == "" {
			t.Fatalf("registration returned incorrect defaults for %s", file.path)
		}
		requestEntInstructions(t, ctx, httpClient, endpoint, owner, http.MethodPut, revision, http.StatusNoContent)
		if other, _ := requestEntInstructions(t, ctx, httpClient, endpoint, visitor, http.MethodGet, "", http.StatusOK); other != body {
			t.Fatalf("administrator-created account returned incorrect defaults for %s", file.path)
		}
	}
	owner = login(ownerEmail)
	for _, file := range instructions {
		if body, _ := requestEntInstructions(t, ctx, httpClient, address+file.path, owner, http.MethodGet, "", http.StatusOK); body != "" {
			t.Fatalf("login restored cleared instructions for %s", file.path)
		}
	}

	if usage, err := client.GetUsage(ctx, testEntRequest(owner, &v1.GetUsageRequest{})); err != nil || !usage.Msg.StorageDisabled {
		t.Fatalf("new installation granted storage: %v, %v", usage, err)
	}
	tier := &v1.SubscriptionTier{Id: "standard", BalanceOnly: true,
		Rights: &v1.BillingRights{StorageBytes: 1 << 20}}
	if _, err := client.UpdateBillingCatalog(ctx, testEntRequest(owner, &v1.UpdateBillingCatalogRequest{
		Catalog: &v1.BillingCatalog{DefaultTierId: tier.Id, Plans: []*v1.SubscriptionPlan{{Id: "standard", Name: "Standard", Term: "unlimited", Tiers: []*v1.SubscriptionTier{tier}}}},
	})); err != nil {
		t.Fatal(err)
	}
	proof := "native Ent \u4fbf\u643a\u5168\u6587\u6d4b\u8bd5"
	path := url.QueryEscape("/portable.md")
	indexFile := address + "/api/files?path=" + path
	verifyEntIndex(t, ctx, httpClient, address, indexFile, proof, owner, visitor)

	created, err := client.CreateConversation(ctx, testEntRequest(owner, &v1.CreateConversationRequest{Title: "Ent \u5de1\u68c0"}))
	if err != nil || created.Msg.GetConversation().GetId() == "" {
		t.Fatalf("create conversation: %v", err)
	}
	chat := created.Msg.GetConversation().GetId()
	if _, err := client.GetTimeline(ctx, testEntRequest(visitor, &v1.GetTimelineRequest{Id: chat})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account timeline: %v", err)
	}
	stream, err := client.WatchConversationWorkspace(ctx, testEntRequest(owner, &v1.WatchConversationWorkspaceRequest{ConversationId: chat}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || stream.Msg().GetSnapshot() == nil {
		t.Fatalf("workspace snapshot missing: %v", stream.Err())
	}
	sent, err := client.SendMessage(ctx, testEntRequest(owner, &v1.SendMessageRequest{Id: chat, Text: proof, RequestId: "test-ent-send"}))
	if err != nil || sent.Msg.GetMessageId() == "" {
		t.Fatalf("send message: %v", err)
	}
	var cursor int64
	for stream.Receive() {
		if event := stream.Msg().GetTimelineEvent(); event != nil && event.GetSequence() > 0 {
			cursor = event.GetSequence()
			break
		}
	}
	if cursor <= 0 {
		t.Fatalf("workspace live timeline did not receive the message: %v", stream.Err())
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	cursor, reply := waitForEntReply(t, ctx, client, owner, chat)
	if _, err := client.SetMessageFeedback(ctx, testEntRequest(owner, &v1.SetMessageFeedbackRequest{
		Id: chat, MessageId: reply, Feedback: v1.MessageFeedback_MESSAGE_FEEDBACK_NEGATIVE.Enum(),
	})); err != nil {
		t.Fatalf("append durable feedback event: %v", err)
	}
	resumed, err := client.WatchConversation(ctx, testEntRequest(owner, &v1.WatchConversationRequest{Id: chat, After: cursor}))
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if !resumed.Receive() || resumed.Msg().GetEvent().GetSequence() <= cursor {
		t.Fatalf("timeline reconnect did not replay after cursor %d: %v", cursor, resumed.Err())
	}
}

func startEntTestServer(t *testing.T, ctx context.Context, dsn string) string {
	t.Helper()
	root := t.TempDir()
	cfg := config.Env{
		Listen: "127.0.0.1:0", DataRoot: root, DatabaseURL: dsn,
		BlobBackend: "localfs", Registration: true,
		BillingCurrency:  "CNY",
		MaxFileBytes:     1 << 20,
		SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		LogFile:          filepath.Join(root, "server.jsonl"),
	}
	serverCtx, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	var serverErr error
	go func() {
		defer close(stopped)
		serverErr = serve(serverCtx, cfg, true)
	}()
	t.Cleanup(func() {
		stop()
		<-stopped
		if serverErr != nil && !errors.Is(serverErr, context.Canceled) {
			t.Errorf("Ent test server: %v", serverErr)
		}
	})
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		body, err := os.ReadFile(cfg.LogFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(body), "\n") {
			var event struct {
				Message string `json:"msg"`
				Address string `json:"address"`
			}
			if json.Unmarshal([]byte(line), &event) == nil && event.Message == "Clara server listening" {
				return "http://" + event.Address
			}
		}
		select {
		case <-stopped:
			t.Fatalf("Ent server stopped before listening: %v", serverErr)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}

func testEntRequest[Message any](token string, message *Message) *connect.Request[Message] {
	request := connect.NewRequest(message)
	request.Header().Set("Authorization", "Bearer "+token)
	return request
}

func requestEntInstructions(t *testing.T, ctx context.Context, client *http.Client, endpoint, token, method, revision string, status int) (string, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if revision != "" {
		request.Header.Set("If-Match", revision)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != status {
		t.Fatalf("%s %s: HTTP %d, want %d", method, request.URL.Path, response.StatusCode, status)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body), response.Header.Get("ETag")
}

func verifyEntIndex(t *testing.T, ctx context.Context, client *http.Client, base, file, proof, owner, visitor string) {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, file, strings.NewReader("---\ntype: memory\ntitle: portable\ndescription: "+proof+"\n---\n# Portable\nbodyonly"))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+owner)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		t.Fatalf("write index document: HTTP %d: %s", response.StatusCode, body)
	}
	response.Body.Close()
	for _, account := range []struct {
		token, term string
		want        int
	}{{owner, proof, 1}, {visitor, proof, 0}, {owner, "bodyonly", 0}} {
		request, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/library/entries?q="+url.QueryEscape(account.term), nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+account.token)
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Entries []struct {
				Path string
			}
		}
		err = json.NewDecoder(response.Body).Decode(&page)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || len(page.Entries) != account.want ||
			(account.want > 0 && page.Entries[0].Path != "/portable.md") {
			t.Fatalf("index search: HTTP %d, %d hits (want %d), %v", response.StatusCode, len(page.Entries), account.want, err)
		}
	}
}

func waitForEntReply(t *testing.T, ctx context.Context, client cloudv1connect.CloudServiceClient, token, chat string) (int64, string) {
	t.Helper()
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		timeline, err := client.GetTimeline(ctx, testEntRequest(token, &v1.GetTimelineRequest{Id: chat}))
		if err != nil {
			t.Fatal(err)
		}
		for _, turn := range timeline.Msg.GetTurns() {
			if turn.GetState() != "completed" {
				continue
			}
			for _, message := range timeline.Msg.GetMessages() {
				if message.GetRole() == "assistant" && message.GetTurnId() == turn.GetId() && message.GetText() != "" {
					return timeline.Msg.GetCursor(), message.GetId()
				}
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for the completed demo turn: %+v", timeline.Msg.GetTurns())
		case <-ticker.C:
		}
	}
}
