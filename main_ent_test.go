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

	"clara-cloud/internal/config"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"clara-cloud/internal/testutil/postgresfixture"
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
	client := clarav1connect.NewCloudServiceClient(httpClient, address+"/api/rpc")
	register := func(email string) string {
		t.Helper()
		response, err := client.Register(ctx, connect.NewRequest(&v1.RegisterRequest{Email: email, Password: "test-flow-password"}))
		if err != nil || response.Msg.GetToken() == "" {
			t.Fatalf("registration returned no session: %v", err)
		}
		return response.Msg.GetToken()
	}
	owner := register("owner@example.test")
	visitor := register("visitor@example.test")
	proof := "native Ent \u4fbf\u643a\u5168\u6587\u6d4b\u8bd5"
	path := url.QueryEscape("/portable.md")
	indexFile := address + "/api/library/index/file?path=" + path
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
		Id: chat, MessageId: reply, Disliked: true,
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
		BlobBackend: "localfs", Registration: true, ModelDemo: true,
		BillingCurrency: "CNY",
		SessionTTL:      time.Hour, MaxFileBytes: 1 << 20,
		SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		LogFile:          filepath.Join(root, "server.jsonl"),
	}
	serverCtx, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	var serverErr error
	go func() {
		defer close(stopped)
		serverErr = serve(serverCtx, cfg)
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

func verifyEntIndex(t *testing.T, ctx context.Context, client *http.Client, base, file, proof, owner, visitor string) {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, file, strings.NewReader("# Portable\n"+proof))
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
		token string
		want  int
	}{{owner, 1}, {visitor, 0}} {
		request, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/library/index?term="+url.QueryEscape(proof), nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+account.token)
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Files []struct {
				Path string
			}
		}
		err = json.NewDecoder(response.Body).Decode(&page)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || len(page.Files) != account.want ||
			(account.want > 0 && page.Files[0].Path != "/portable.md") {
			t.Fatalf("index search: HTTP %d, %d hits (want %d), %v", response.StatusCode, len(page.Files), account.want, err)
		}
	}
}

func waitForEntReply(t *testing.T, ctx context.Context, client clarav1connect.CloudServiceClient, token, chat string) (int64, string) {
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
