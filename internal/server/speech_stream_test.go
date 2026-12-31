package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/ent/cloud/billingcharge"
	"clara/internal/apipath"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	agent "clara/internal/selected/agent/cloud"
	audit "clara/internal/selected/audit/cloud"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/chat/cloud/api"
	runtimesettings "clara/internal/selected/settings/cloud"
	"clara/internal/testutil/toolfixture"
	"clara/pkg/tool/audio"
	"connectrpc.com/connect"
)

func TestSpeechStreamForwardsAudioBeforeSynthesisEnds(t *testing.T) {
	for _, scenario := range []string{"complete", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			sendTail := make(chan struct{})
			stopped := make(chan struct{})
			first := []byte{1, 2, 3, 4}
			tail := []byte{5, 6}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/audio/speech" || r.Method != http.MethodPost {
					http.NotFound(w, r)
					return
				}
				if err := r.ParseForm(); err != nil || r.FormValue("text") != "\u6d4b\u8bd5\u8bed\u97f3\u3002" {
					t.Errorf("synthesis text=%q, error=%v", r.FormValue("text"), err)
				}
				w.Header().Set("Content-Type", "audio/pcm")
				w.Header().Set("X-Sample-Rate", "16000")
				_, _ = w.Write(first)
				w.(http.Flusher).Flush()
				select {
				case <-sendTail:
					_, _ = w.Write(tail)
				case <-r.Context().Done():
					close(stopped)
				}
			}))
			t.Cleanup(upstream.Close)
			fixture, request, client := speechStreamFixture(t, upstream.URL)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			speechConfig, err := client.GetSpeech(ctx, preferenceRequest(&v1.GetSpeechRequest{}, fixture.token["one"]))
			if err != nil {
				t.Fatal(err)
			}
			stream := openSpeechStream(t, ctx, client, request, fixture.token["one"])
			if frame := readSpeechFrame(t, stream, first); frame.SampleRate != 16000 || !frame.WaitForCompletion ||
				frame.CacheRevision == "" || frame.CacheRevision != speechConfig.Msg.CacheRevision {
				t.Fatalf("first speech frame = %v, configuration = %v", frame, speechConfig.Msg)
			}
			header := stream.ResponseHeader()
			if header.Get("Content-Type") != "application/connect+proto" ||
				header.Get("Cache-Control") != "no-store" || header.Get("X-Accel-Buffering") != "no" {
				t.Fatalf("stream headers = %v", header)
			}
			switch scenario {
			case "complete":
				close(sendTail)
				if frame := readSpeechFrame(t, stream, tail); frame.SampleRate != 0 || frame.CacheRevision != "" || frame.WaitForCompletion {
					t.Fatalf("metadata repeated in tail frame: %v", frame)
				}
				requireSpeechStreamEnd(t, stream, 0)
			case "cancel":
				cancel()
				select {
				case <-stopped:
				case <-time.After(2 * time.Second):
					t.Fatal("Breeze request did not stop after client cancellation")
				}
			}
			files, _, err := fixture.app.Blobs.ListConversationFiles(t.Context(), "one", "", "", 10)
			if err != nil || len(files) != 0 {
				t.Fatalf("conversation files = %v, error = %v", files, err)
			}
		})
	}
}

func speechQuestionID(t *testing.T, fixture libraryFixture, conversationID string) string {
	t.Helper()
	row, err := fixture.app.Auth.DB.Event.Create().SetConversationID(conversationID).SetTurnID("test-turn").
		SetKind("question").SetCreatedAt(3).
		SetBody(`[{"id":"color","text":"Color?","options":["Blue","Red"]},{"id":"reason","text":"Why?"}]`).Save(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	prompt := chatapi.AsEvent(row).QuestionMessage
	if prompt == nil || prompt.Id == "" || !prompt.SpeechEligible {
		t.Fatalf("missing speech target for question: %v", prompt)
	}
	return prompt.Id
}

func TestSpeechStreamReadsQuestionAndOptions(t *testing.T) {
	pcm := []byte{1, 0}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		if text := r.FormValue("text"); text != "Color?\n1. Blue\n2. Red\n\nWhy?" {
			t.Errorf("synthesis text = %q", text)
		}
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write(pcm)
	}))
	t.Cleanup(upstream.Close)
	fixture, request, client := speechStreamFixture(t, upstream.URL)
	request.MessageId = speechQuestionID(t, fixture, request.ConversationId)
	stream := openSpeechStream(t, t.Context(), client, request, fixture.token["one"])
	readSpeechFrame(t, stream, pcm)
	requireSpeechStreamEnd(t, stream, 0)
}

func TestSpeechStreamChecksSessionAndMessage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a rejected request reached Breeze")
		http.NotFound(w, r)
	}))
	t.Cleanup(upstream.Close)
	fixture, valid, client := speechStreamFixture(t, upstream.URL)
	questionID := speechQuestionID(t, fixture, valid.ConversationId)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	otherConversation, err := fixture.app.Agents.Conversations.Create(ctx, "one", "\u5176\u4ed6\u4f1a\u8bdd", false)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, token, conversationID, messageID string
		want                                   connect.Code
	}{
		{"missing token", "", valid.ConversationId, valid.MessageId, connect.CodeUnauthenticated},
		{"invalid token", strings.Repeat("0", 64), valid.ConversationId, valid.MessageId, connect.CodeUnauthenticated},
		{"other account", fixture.token["two"], valid.ConversationId, valid.MessageId, connect.CodeNotFound},
		{"wrong conversation", fixture.token["one"], otherConversation.ID, valid.MessageId, connect.CodeNotFound},
		{"other account question", fixture.token["two"], valid.ConversationId, questionID, connect.CodeNotFound},
		{"wrong conversation question", fixture.token["one"], otherConversation.ID, questionID, connect.CodeNotFound},
		{"wrong role", fixture.token["one"], valid.ConversationId, "user-message", connect.CodeNotFound},
		{"missing message", fixture.token["one"], valid.ConversationId, "missing-message", connect.CodeNotFound},
		{"empty message ID", fixture.token["one"], valid.ConversationId, "", connect.CodeInvalidArgument},
		{"oversized request", fixture.token["one"], valid.ConversationId, strings.Repeat("x", 1<<20), connect.CodeResourceExhausted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := connect.NewRequest(&v1.StreamMessageSpeechRequest{ConversationId: tc.conversationID, MessageId: tc.messageID})
			if tc.token != "" {
				request.Header().Set("Authorization", "Bearer "+tc.token)
			}
			stream, err := client.StreamMessageSpeech(ctx, request)
			if err == nil {
				defer stream.Close()
				if stream.Receive() {
					t.Fatal("received audio for an invalid request")
				}
				err = stream.Err()
			}
			if connect.CodeOf(err) != tc.want || tc.token != "" && strings.Contains(err.Error(), tc.token) {
				t.Fatalf("stream error = %v, want code %v with no token", err, tc.want)
			}
		})
	}
}

func TestSpeechStreamUsesConnectTerminalErrors(t *testing.T) {
	const upstreamDetail = "private upstream detail"
	for _, tc := range []struct {
		name       string
		httpStatus int
		audio      []byte
		want       connect.Code
		reason     string
	}{
		{name: "upstream failure before first frame", httpStatus: http.StatusBadGateway, want: connect.CodeUnavailable, reason: "speech_unavailable"},
		{name: "provider busy", httpStatus: http.StatusConflict, want: connect.CodeResourceExhausted, reason: "speech_busy"},
		{name: "invalid audio after first frame", httpStatus: http.StatusOK, audio: []byte{1, 2, 3}, want: connect.CodeUnavailable, reason: "speech_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/audio/speech" {
					http.NotFound(w, r)
					return
				}
				if tc.httpStatus != http.StatusOK {
					http.Error(w, upstreamDetail, tc.httpStatus)
					return
				}
				w.Header().Set("Content-Type", "audio/pcm")
				_, _ = w.Write(tc.audio)
			}))
			t.Cleanup(upstream.Close)
			fixture, request, client := speechStreamFixture(t, upstream.URL)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			stream := openSpeechStream(t, ctx, client, request, fixture.token["one"])
			if tc.audio != nil {
				readSpeechFrame(t, stream, []byte{1, 2})
			}
			err := requireSpeechStreamEnd(t, stream, tc.want)
			requireErrorDetail(t, err, tc.reason)
			if strings.Contains(err.Error(), upstreamDetail) || strings.Contains(err.Error(), upstream.URL) {
				t.Fatalf("stream leaked provider details: %v", err)
			}
		})
	}
}

func TestSpeechStreamKeepsItsChannelSnapshot(t *testing.T) {
	type synthesis struct{ voice, instruction string }
	requests := make(chan synthesis, 2)
	releaseFirst := make(chan struct{})
	first := []byte{1, 0}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		values := synthesis{r.FormValue("voice_id"), r.FormValue("instruction")}
		select {
		case requests <- values:
		case <-r.Context().Done():
			return
		}
		if values.voice == "voice-a" {
			select {
			case <-releaseFirst:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write(first)
	}))
	t.Cleanup(upstream.Close)
	fixture, request, client := speechStreamFixture(t, upstream.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := fixture.app.Auth.DB.Account.UpdateOneID("one").SetAdmin(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	token := fixture.token["one"]
	before, err := client.GetSpeech(ctx, preferenceRequest(&v1.GetSpeechRequest{}, token))
	if err != nil || before.Msg.CacheRevision == "" {
		t.Fatalf("initial speech configuration = %v, error = %v", before, err)
	}

	type openResult struct {
		stream *connect.ServerStreamForClient[v1.StreamMessageSpeechResponse]
		err    error
	}
	opened := make(chan openResult, 1)
	go func() {
		stream, err := client.StreamMessageSpeech(ctx, preferenceRequest(request, token))
		opened <- openResult{stream, err}
	}()
	select {
	case got := <-requests:
		if got != (synthesis{"voice-a", "Read steadily."}) {
			t.Fatalf("initial upstream request = %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("initial stream did not reach Breeze")
	}

	channels := fixture.app.Agents.ToolChannels
	channel, err := channels.Resolve(ctx, "one", toolchannel.Speech)
	if err != nil {
		t.Fatal(err)
	}
	channel.Voice.Voices[0].ID = "voice-b"
	channel.Voice.Instruction = "Read softly."
	channel.Voice.RequestTimeout = 4 * time.Second
	if _, err := channels.Put(ctx, audit.Actor{Identity: "one"}, channel, nil); err != nil {
		t.Fatal(err)
	}
	after, err := client.GetSpeech(ctx, preferenceRequest(&v1.GetSpeechRequest{}, token))
	if err != nil || after.Msg.CacheRevision == "" || after.Msg.CacheRevision == before.Msg.CacheRevision {
		t.Fatalf("updated speech configuration = %v, error = %v", after, err)
	}

	close(releaseFirst)
	result := <-opened
	if result.err != nil {
		t.Fatal(result.err)
	}
	defer result.stream.Close()
	if frame := readSpeechFrame(t, result.stream, first); frame.CacheRevision != before.Msg.CacheRevision {
		t.Fatalf("old stream used the new speech configuration: %v", frame)
	}
	requireSpeechStreamEnd(t, result.stream, 0)

	next := openSpeechStream(t, ctx, client, request, token)
	if frame := readSpeechFrame(t, next, first); frame.CacheRevision != after.Msg.CacheRevision {
		t.Fatalf("new stream used the old speech configuration: %v", frame)
	}
	requireSpeechStreamEnd(t, next, 0)
	select {
	case got := <-requests:
		if got != (synthesis{"voice-b", "Read softly."}) {
			t.Fatalf("new upstream request = %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("new stream did not reach Breeze")
	}
}

func speechStreamFixture(t *testing.T, upstreamURL string) (libraryFixture, *v1.StreamMessageSpeechRequest, cloudv1connect.CloudServiceClient) {
	t.Helper()
	ctx := t.Context()
	fixture := testLibrary(t, 0)
	app := fixture.app
	cfg := app.Auth.Config
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, nil, 1, app.Log).Services
	app.Agents.ToolChannels = toolfixture.Enable(t, app.Auth.DB, toolchannel.Channel{
		Kind: toolchannel.Speech, Provider: "breeze", Endpoint: upstreamURL, WSURL: upstreamURL + "/unsupported-websocket",
		Voice: runtimesettings.Speech{
			Voices:      []audio.Voice{{Alias: "默认", ID: "voice-a"}},
			Instruction: "Read steadily.", RequestTimeout: 5 * time.Second,
		},
	})

	chat, err := app.Agents.Conversations.Create(ctx, "one", "\u8bed\u97f3\u9a8c\u6536", false)
	if err != nil {
		t.Fatal(err)
	}
	messages := app.Auth.DB.Message
	// Branching can repeatedly prefix the key of an inherited assistant message.
	messageID := strings.Repeat(chat.ID+":", 200) + "assistant-message"
	if len(messageID) < 4096 {
		t.Fatalf("branch message fixture is only %d bytes", len(messageID))
	}
	if err := messages.CreateBulk(
		messages.Create().SetKey(messageID).SetConversationID(chat.ID).SetTurnID("test-turn").SetRole("assistant").SetBody("\u6d4b\u8bd5\u8bed\u97f3\u3002").SetCreatedAt(1),
		messages.Create().SetKey("user-message").SetConversationID(chat.ID).SetTurnID("test-turn").SetRole("user").SetBody("\u7528\u6237\u8f93\u5165").SetCreatedAt(2),
	).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app.Handler(cfg))
	t.Cleanup(server.Close)
	client := cloudv1connect.NewCloudServiceClient(server.Client(), server.URL+apipath.Prefix+"/rpc")
	return fixture, &v1.StreamMessageSpeechRequest{ConversationId: chat.ID, MessageId: messageID}, client
}

func openSpeechStream(t *testing.T, ctx context.Context, client cloudv1connect.CloudServiceClient, request *v1.StreamMessageSpeechRequest, token string) *connect.ServerStreamForClient[v1.StreamMessageSpeechResponse] {
	t.Helper()
	stream, err := client.StreamMessageSpeech(ctx, preferenceRequest(request, token))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	return stream
}

func readSpeechFrame(t *testing.T, stream *connect.ServerStreamForClient[v1.StreamMessageSpeechResponse], want []byte) *v1.StreamMessageSpeechResponse {
	t.Helper()
	if !stream.Receive() || !bytes.Equal(stream.Msg().Pcm, want) {
		t.Fatalf("speech frame = %v, stream error = %v, want PCM %v", stream.Msg(), stream.Err(), want)
	}
	return stream.Msg()
}

func requireSpeechStreamEnd(t *testing.T, stream *connect.ServerStreamForClient[v1.StreamMessageSpeechResponse], want connect.Code) error {
	t.Helper()
	if stream.Receive() {
		t.Fatalf("unexpected speech frame = %v", stream.Msg())
	}
	err := stream.Err()
	if (want == 0 && err != nil) || (want != 0 && connect.CodeOf(err) != want) {
		t.Fatalf("stream terminal error = %v, want code %v", err, want)
	}
	return err
}

func TestSpeechChannelPreferencesAndCharges(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var input struct {
			Voice string `json:"voice_id"`
		}
		if r.URL.Path != "/v1/tools/tts" || r.Header.Get("Authorization") != "Bearer test-key" ||
			json.NewDecoder(r.Body).Decode(&input) != nil || input.Voice != "tide" {
			t.Error("unexpected synthesis request")
		}
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write([]byte{1, 0})
	}))
	t.Cleanup(upstream.Close)
	fixture, request, client := speechStreamFixture(t, upstream.URL)
	db := fixture.app.Auth.DB
	channels := fixture.app.Agents.ToolChannels
	ctx := t.Context()
	token := fixture.token["one"]
	actor := audit.Actor{Identity: "one"}
	if _, err := client.SetSpeech(ctx, preferenceRequest(&v1.SetSpeechRequest{Voice: "默认"}, token)); err != nil {
		t.Fatal(err)
	}
	key := "test-key"
	ch, err := channels.Put(ctx, actor, toolchannel.Channel{
		Kind: toolchannel.Speech, Name: "New voice", Enabled: true, Provider: "deepseek", Endpoint: upstream.URL, Price: "1.5",
	}, &key)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := channels.Wallet.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Tiers[0].Rights.Speech.ChannelID = ch.ID
	if _, err = channels.Wallet.SaveCatalog(ctx, actor, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	voices, err := client.GetSpeech(ctx, preferenceRequest(&v1.GetSpeechRequest{}, token))
	if err != nil || voices.Msg.Selected != "海星" || voices.Msg.CacheRevision == "" || strings.Join(voices.Msg.Voices, ",") != "海星,暗潮" {
		t.Fatalf("speech after switching channels = %v, error = %v", voices, err)
	}
	if _, err := client.SetSpeech(ctx, preferenceRequest(&v1.SetSpeechRequest{Voice: "默认"}, token)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("old voice should be unavailable, error = %v", err)
	}
	if _, err := client.SetSpeech(ctx, preferenceRequest(&v1.SetSpeechRequest{Voice: "暗潮"}, token)); err != nil {
		t.Fatal(err)
	}
	text := &v1.SynthesizeSpeechRequest{ConversationId: request.ConversationId, Text: "你好!"}
	if _, err := client.SynthesizeSpeech(ctx, preferenceRequest(text, token)); connect.CodeOf(err) != connect.CodeResourceExhausted || calls.Load() != 0 {
		t.Fatalf("unfunded generation: error = %v, calls = %d", err, calls.Load())
	} else {
		requireErrorDetail(t, err, "insufficient_credit")
	}
	if err := db.Account.UpdateOneID("one").SetBillingBalance("1").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	stream := openSpeechStream(t, ctx, client, request, token)
	if frame := readSpeechFrame(t, stream, []byte{1, 0}); frame.SampleRate != 24000 || frame.CacheRevision == voices.Msg.CacheRevision || frame.WaitForCompletion {
		t.Fatalf("voice change did not refresh stream metadata: %v", frame)
	}
	requireSpeechStreamEnd(t, stream, 0)
	saved, err := client.SynthesizeSpeech(ctx, preferenceRequest(text, token))
	if err != nil || saved.Msg.Path == "" {
		t.Fatalf("saved audio = %v, error = %v", saved, err)
	}
	charges, err := db.BillingCharge.Query().Order(billingcharge.ByID()).All(ctx)
	if err != nil || len(charges) != 2 || charges[0].Kind != "speech" || charges[0].Quantity != 9 || charges[0].Amount != "0.00135" ||
		charges[1].Quantity != 5 || charges[1].Amount != "0.00075" || charges[1].BalanceAfter != "0.9979" {
		t.Fatalf("charges = %v, error = %v", charges, err)
	}

	ch.Enabled = false
	if _, err = channels.Put(ctx, actor, ch, nil); err != nil {
		t.Fatal(err)
	}
	disabled, err := client.GetSpeech(ctx, preferenceRequest(&v1.GetSpeechRequest{}, token))
	if err != nil || len(disabled.Msg.Voices) != 0 || disabled.Msg.Selected != "" || disabled.Msg.CacheRevision != "" {
		t.Fatalf("disabled speech = %v, error = %v", disabled, err)
	}
	if _, err := client.SynthesizeSpeech(ctx, preferenceRequest(text, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition || calls.Load() != 2 {
		t.Fatalf("disabled generation: error = %v, calls = %d", err, calls.Load())
	}
}
