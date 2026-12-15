package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/agent"
	"clara/internal/audit"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/secret"
	"connectrpc.com/connect"
)

func TestAutomationInboxHTTPAndRPC(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	app := fixture.app
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, nil, 1, app.Log)
	key, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	app.Agents.AutomationSecrets = key
	handler := app.Handler(app.Auth.Config)
	server := httptest.NewServer(handler)
	defer server.Close()
	client := cloudv1connect.NewCloudServiceClient(server.Client(), server.URL+"/api/rpc")
	ctx := t.Context()
	owner := fixture.token["one"]
	other := fixture.token["two"]

	create := func(token string, rule *v1.Automation) *v1.PutAutomationResponse {
		t.Helper()
		result, err := client.PutAutomation(ctx, preferenceRequest(&v1.PutAutomationRequest{Automation: rule}, token))
		if err != nil {
			t.Fatal(err)
		}
		if result.Msg.InboxToken != "" && result.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("inbox credentials are cacheable")
		}
		return result.Msg
	}
	cron := create(owner, &v1.Automation{Title: "\u65e7\u7248 Cron", Prompt: "\u6c47\u603b", Enabled: true, Expression: "* * * * *"})
	if cron.InboxToken != "" || cron.Automation.GetCron().GetExpression() != "* * * * *" || cron.Automation.NextAt <= 0 {
		t.Fatal("legacy schedule did not round trip")
	}
	inbox := create(owner, &v1.Automation{
		Title: "\u6536\u4ef6\u7bb1", Prompt: "\u68c0\u67e5", Enabled: true,
		Trigger: &v1.Automation_Inbox{Inbox: &v1.AutomationInboxTrigger{}},
	})
	otherInbox := create(other, &v1.Automation{
		Title: "\u53e6\u4e00\u4e2a\u6536\u4ef6\u7bb1", Prompt: "\u68c0\u67e5", Enabled: true,
		Trigger: &v1.Automation_Inbox{Inbox: &v1.AutomationInboxTrigger{}},
	})
	if inbox.InboxToken == "" || inbox.Automation.GetInbox() == nil || inbox.Automation.NextAt != 0 {
		t.Fatal("inbox trigger did not round trip")
	}
	getToken := &v1.GetAutomationInboxTokenRequest{AutomationId: inbox.Automation.Id}
	if _, err := client.GetAutomationInboxToken(ctx, preferenceRequest(getToken, other)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account token read: %v", err)
	}
	if _, err := client.GetAutomationInboxToken(ctx, preferenceRequest(&v1.GetAutomationInboxTokenRequest{
		AutomationId: cron.Automation.Id,
	}, owner)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("token read for Cron: %v", err)
	}
	assertToken := func(want string) {
		t.Helper()
		result, err := client.GetAutomationInboxToken(ctx, preferenceRequest(getToken, owner))
		if err != nil {
			t.Fatal(err)
		}
		if result.Msg.Token != want || result.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("inbox token or cache policy did not round trip")
		}
	}
	assertToken(inbox.InboxToken)
	listed, err := client.ListAutomations(ctx, preferenceRequest(&v1.ListAutomationsRequest{}, owner))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(listed.Msg.String(), inbox.InboxToken) {
		t.Fatal("inbox token exposed by the rules list")
	}
	if err := app.Auth.DB.Automation.UpdateOneID(inbox.Automation.Id).SetInboxTokenCiphertext([]byte{}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	assertToken("")

	post := func(token, key, mediaType, body string, chunked bool, want int) map[string]string {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/automations/"+inbox.Automation.Id+"/inbox", strings.NewReader(body)).WithContext(ctx)
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", mediaType)
		if key != "" {
			request.Header.Set("Idempotency-Key", key)
		}
		if chunked {
			request.ContentLength = -1
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("status %d, want %d: %s", response.Code, want, response.Body)
		}
		var value map[string]string
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	const mediaType = "application/json"
	const message = "{\"from\":\"\u76d1\u63a7\",\"topic\":\"payments\",\"subject\":\"\u544a\u8b66\",\"body\":\"\u9700\u8981\u5904\u7406\",\"number\":42}"
	post(owner, "", mediaType, message, false, http.StatusUnauthorized)
	post(otherInbox.InboxToken, "", mediaType, message, false, http.StatusUnauthorized)
	post(inbox.InboxToken, "", "text/plain", message, false, http.StatusUnsupportedMediaType)
	post(inbox.InboxToken, "", mediaType, "{bad json}", false, http.StatusBadRequest)
	post(inbox.InboxToken, strings.Repeat("k", 129), mediaType, message, false, http.StatusBadRequest)
	oversized := `"` + strings.Repeat("a", agent.AutomationInboxMaxBytes) + `"`
	post(inbox.InboxToken, "", mediaType, oversized, false, http.StatusRequestEntityTooLarge)
	post(inbox.InboxToken, "", mediaType, oversized, true, http.StatusRequestEntityTooLarge)

	catalog, err := app.billingService().Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	catalog.DefaultTierID = ""
	catalog, err = app.billingService().SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog)
	if err != nil {
		t.Fatal(err)
	}
	if value := post(inbox.InboxToken, "first", mediaType, message, false, http.StatusForbidden); value["error"] != "personal_agent_unavailable" {
		t.Fatalf("missing entitlement: %v", value)
	}
	if _, err := client.RotateAutomationInboxToken(ctx, preferenceRequest(&v1.RotateAutomationInboxTokenRequest{AutomationId: inbox.Automation.Id}, owner)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("rotated credentials after losing access: %v", err)
	}
	catalog.DefaultTierID = catalog.Tiers[0].ID
	if _, err := app.billingService().SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	receipt := post(inbox.InboxToken, "first", mediaType, message, false, http.StatusAccepted)["id"]
	if receipt == "" {
		t.Fatal("event ID missing")
	}
	for i := range agent.AutomationMessagePageSize {
		post(inbox.InboxToken, fmt.Sprintf("event-%d", i), mediaType, "[]", false, http.StatusAccepted)
	}
	if value := post(inbox.InboxToken, "first", mediaType, `{}`, false, http.StatusConflict); value["error"] != "idempotency_conflict" {
		t.Fatalf("wrong conflict: %v", value)
	}

	list := func(token string, before int64) (*connect.Response[v1.ListAutomationMessagesResponse], error) {
		return client.ListAutomationMessages(ctx, preferenceRequest(&v1.ListAutomationMessagesRequest{
			AutomationId: inbox.Automation.Id, Before: before,
		}, token))
	}
	if _, err := list(other, 0); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account history: %v", err)
	}
	first, err := list(owner, 0)
	if err != nil || len(first.Msg.Messages) != agent.AutomationMessagePageSize || first.Msg.NextBefore <= 0 {
		t.Fatalf("first page: %v %v", first, err)
	}
	second, err := list(owner, first.Msg.NextBefore)
	if err != nil || len(second.Msg.Messages) != 1 || second.Msg.NextBefore != 0 {
		t.Fatalf("second page: %v %v", second, err)
	}
	item := second.Msg.Messages[0]
	if item.Id != receipt || item.From != "\u76d1\u63a7" || item.Topic != "payments" || item.Subject != "\u544a\u8b66" ||
		item.Body != "\u9700\u8981\u5904\u7406" || item.RawJson != message || item.Delivered || item.ReadAt != 0 || item.ReadByClara {
		t.Fatalf("message: %v", item)
	}

	mark := &v1.MarkAutomationMessageReadRequest{AutomationId: inbox.Automation.Id, MessageId: receipt}
	if _, err := client.MarkAutomationMessageRead(ctx, preferenceRequest(mark, other)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account read update: %v", err)
	}
	if _, err := client.MarkAutomationMessageRead(ctx, preferenceRequest(mark, owner)); err != nil {
		t.Fatal(err)
	}
	marked, err := list(owner, first.Msg.NextBefore)
	if err != nil || len(marked.Msg.Messages) != 1 || marked.Msg.Messages[0].ReadAt != 0 || marked.Msg.Messages[0].ReadByClara || marked.Msg.Messages[0].Delivered {
		t.Fatalf("legacy mark RPC changed the receipt: %v %v", marked, err)
	}

	manual := &v1.AddAutomationMessageRequest{
		AutomationId: inbox.Automation.Id, RequestId: "client-1", Subject: "\u624b\u52a8\u544a\u8b66", Topic: "tests", Body: "\u68c0\u67e5\u6d4b\u8bd5\u901a\u77e5",
	}
	added, err := client.AddAutomationMessage(ctx, preferenceRequest(manual, owner))
	if err != nil || added.Msg.MessageId == "" {
		t.Fatalf("add message: %v %v", added, err)
	}
	manual.Body = "\u4e0d\u540c\u6b63\u6587"
	if _, err := client.AddAutomationMessage(ctx, preferenceRequest(manual, owner)); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("conflicting manual retry: %v", err)
	}

	inbox.Automation.Enabled = false
	if saved := create(owner, inbox.Automation); saved.InboxToken != "" || saved.Automation.Enabled {
		t.Fatal("paused rule returned credentials or remained enabled")
	}
	if value := post(inbox.InboxToken, "first", mediaType, message, false, http.StatusAccepted); value["id"] != receipt {
		t.Fatal("replay did not return original receipt while paused")
	}
	if value := post(inbox.InboxToken, "new", mediaType, message, false, http.StatusConflict); value["error"] != "paused" {
		t.Fatalf("wrong paused result: %v", value)
	}
	manual.RequestId = "client-2"
	if _, err := client.AddAutomationMessage(ctx, preferenceRequest(manual, owner)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("manual message while paused: %v", err)
	}
	inboxRun := &v1.RunAutomationNowRequest{AutomationId: inbox.Automation.Id, RequestId: "run-1"}
	if _, err := client.RunAutomationNow(ctx, preferenceRequest(inboxRun, owner)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("run without a message for an inbox: %v", err)
	}
	cron.Automation.Enabled = false
	pausedCron := create(owner, cron.Automation).Automation
	runNow := &v1.RunAutomationNowRequest{AutomationId: pausedCron.Id, RequestId: "run-1"}
	run, err := client.RunAutomationNow(ctx, preferenceRequest(runNow, owner))
	if err != nil || run.Msg.Id == "" {
		t.Fatalf("run paused rule: %v %v", run, err)
	}
	retry, err := client.RunAutomationNow(ctx, preferenceRequest(runNow, owner))
	if err != nil || retry.Msg.Id != run.Msg.Id {
		t.Fatalf("manual run retry: %v %v", retry, err)
	}

	remove := &v1.DeleteAutomationMessageRequest{AutomationId: inbox.Automation.Id, MessageId: receipt}
	if _, err := client.DeleteAutomationMessage(ctx, preferenceRequest(remove, other)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account deletion: %v", err)
	}
	deleted, err := client.DeleteAutomationMessage(ctx, preferenceRequest(remove, owner))
	if err != nil || !deleted.Msg.DeliveryCancelled {
		t.Fatalf("delete pending message: %v %v", deleted, err)
	}
	if value := post(inbox.InboxToken, "first", mediaType, message, false, http.StatusAccepted); value["id"] != receipt {
		t.Fatal("deleted HTTP message lost its receipt")
	}
	tail, err := list(owner, first.Msg.NextBefore)
	if err != nil || len(tail.Msg.Messages) != 0 {
		t.Fatalf("deleted message remained visible: %v %v", tail, err)
	}

	request := &v1.RotateAutomationInboxTokenRequest{AutomationId: inbox.Automation.Id}
	if _, err := client.RotateAutomationInboxToken(ctx, preferenceRequest(request, other)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account rotation: %v", err)
	}
	rotation, err := client.RotateAutomationInboxToken(ctx, preferenceRequest(request, owner))
	if err != nil || rotation.Msg.Token == "" || rotation.Msg.Token == inbox.InboxToken || rotation.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("rotation did not return a new non-cacheable token")
	}
	assertToken(rotation.Msg.Token)
	post(inbox.InboxToken, "first", mediaType, message, false, http.StatusUnauthorized)
	if value := post(rotation.Msg.Token, "first", mediaType, message, false, http.StatusAccepted); value["id"] != receipt {
		t.Fatal("rotation did not preserve the receipt")
	}
	if err := app.Auth.DB.Account.UpdateOneID("one").SetDisabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	post(rotation.Msg.Token, "first", mediaType, message, false, http.StatusUnauthorized)
}
