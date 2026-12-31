package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/apipath"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	agent "clara/internal/selected/agent/cloud"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	requestlog "clara/internal/selected/observability/cloud"
	runtimesettings "clara/internal/selected/settings/cloud"
	"clara/internal/testutil/toolfixture"
	"clara/pkg/tool/audio"
	"connectrpc.com/connect"
)

func TestRecognizeSpeechRPC(t *testing.T) {
	ctx := t.Context()
	fixture := testLibrary(t, 0)
	app := fixture.app
	db := app.Auth.DB
	app.Agents = agent.New(db, app.Blobs, nil, nil, 1, app.Log).Services
	recording, err := audio.EncodeWAV(make([]byte, 120*16000*2), 16000)
	if err != nil {
		t.Fatal(err)
	}
	request := &v1.RecognizeSpeechRequest{Audio: recording}
	if _, err := app.endpoints().RecognizeSpeech(ctx, preferenceRequest(request, fixture.token["one"])); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("disabled ASR = %v", err)
	} else {
		requireErrorDetail(t, err, "tool_channel_unavailable")
	}

	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, `{"request_id":"speech","text":"","duration_ms":120000}`)
	}))
	defer upstream.Close()
	limits := runtimesettings.ToolLimits{ASRBytes: 5 << 20, ASRSeconds: 150}
	channels := toolfixture.Enable(t, db, toolchannel.Channel{Kind: toolchannel.ASR, Provider: "deepseek", Endpoint: upstream.URL, Price: "0.78", Limits: limits})
	app.Agents.ToolChannels = channels
	clientLimits, err := app.endpoints().GetClientLimits(ctx, preferenceRequest(&v1.GetClientLimitsRequest{}, fixture.token["one"]))
	if err != nil || clientLimits.Msg.Limits["asr_bytes"] != int64(limits.ASRBytes) || clientLimits.Msg.Limits["asr_seconds"] != int64(limits.ASRSeconds) {
		t.Fatalf("dictation limits = %v, %v", clientLimits, err)
	}
	if err := channels.Wallet.EnsureCurrency(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Account.UpdateOneID("one").SetBillingBalance("1").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app.Handler(app.Auth.Config))
	defer server.Close()
	client := cloudv1connect.NewCloudServiceClient(server.Client(), server.URL+apipath.Prefix+"/rpc")
	if _, err := client.RecognizeSpeech(ctx, connect.NewRequest(request)); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unauthenticated ASR = %v", err)
	}
	for _, test := range []struct {
		account string
		audio   []byte
		reason  string
	}{
		{"one", nil, "asr_audio_invalid"},
		{"one", make([]byte, limits.ASRBytes+1), "asr_audio_too_large"},
		{"two", recording, "insufficient_credit"},
		{"one", recording, "asr_busy"},
	} {
		_, err := client.RecognizeSpeech(ctx, preferenceRequest(&v1.RecognizeSpeechRequest{Audio: test.audio}, fixture.token[test.account]))
		requireErrorDetail(t, err, test.reason)
	}
	response, err := client.RecognizeSpeech(ctx, preferenceRequest(request, fixture.token["one"]))
	if err != nil || response.Msg.Text != "" || response.Msg.DurationMs != 120000 || calls.Load() != 2 {
		t.Fatalf("silence = %+v, %v, calls = %d", response, err, calls.Load())
	}

	rows, err := db.RequestLog.Query().Where(logrow.KindEQ("asr"), logrow.AccountIDEQ("one")).WithRequestBodies().Order(logrow.ByID()).All(ctx)
	if err != nil || len(rows) != 2 || rows[0].State != "failed" || rows[0].Amount != nil {
		t.Fatalf("ASR logs = %+v, %v", rows, err)
	}
	var usage requestlog.Usage
	if json.Unmarshal(rows[1].Usage, &usage) != nil || usage.Quantity == nil || *usage.Quantity != 120 || rows[1].Amount == nil || *rows[1].Amount != "0.026" {
		t.Fatalf("silent recording charge = %+v", rows[1])
	}
	for _, row := range rows {
		for _, body := range row.Edges.RequestBodies {
			if len(body.Body) != 0 {
				t.Fatal("dictation persisted a request body")
			}
		}
	}
	if count, err := db.Conversation.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("conversations after dictation = %d, %v", count, err)
	}
	if count, err := db.Blob.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("blobs after dictation = %d, %v", count, err)
	}
}
