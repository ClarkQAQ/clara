package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/apipath"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"clara-cloud/internal/runtimesettings"
	"clara-cloud/internal/speech"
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
			if frame := readSpeechFrame(t, stream, first); frame.SampleRate != 16000 ||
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
				if frame := readSpeechFrame(t, stream, tail); frame.SampleRate != 0 || frame.CacheRevision != "" {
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

func TestSpeechStreamChecksSessionAndMessage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a rejected request reached Breeze")
		http.NotFound(w, r)
	}))
	t.Cleanup(upstream.Close)
	fixture, valid, client := speechStreamFixture(t, upstream.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	otherConversation, err := fixture.app.Agents.Create(ctx, "one", "\u5176\u4ed6\u4f1a\u8bdd", false)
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

func TestSpeechStreamKeepsItsRuntimeVoiceSnapshot(t *testing.T) {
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

	settings, err := client.GetRuntimeSettings(ctx, preferenceRequest(&v1.GetRuntimeSettingsRequest{}, token))
	if err != nil {
		t.Fatal(err)
	}
	update := &v1.UpdateRuntimeSettingsRequest{
		Revision: settings.Msg.Settings.Revision,
		Group: &v1.UpdateRuntimeSettingsRequest_Speech{Speech: &v1.RuntimeSpeechSettings{
			Voices: []*v1.RuntimeSpeechVoice{{Alias: "\u9ed8\u8ba4", Id: "voice-b"}}, DefaultVoice: "\u9ed8\u8ba4",
			Instruction: "Read softly.", CfgScale: 1, Seed: 42, RequestTimeout: "4s", MaxAudioBytes: 1024,
		}},
	}
	if _, err := client.UpdateRuntimeSettings(ctx, preferenceRequest(update, token)); err != nil {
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

func speechStreamFixture(t *testing.T, upstreamURL string) (libraryFixture, *v1.StreamMessageSpeechRequest, clarav1connect.CloudServiceClient) {
	t.Helper()
	ctx := t.Context()
	fixture := testLibrary(t, 0)
	app := fixture.app
	cfg := app.Auth.Config
	cfg.SpeechHTTPURL = upstreamURL
	cfg.SpeechWSURL = upstreamURL + "/unsupported-websocket"
	app.Auth.Config = cfg
	defaults := runtimesettings.Defaults()
	defaults.Speech.Voices = []runtimesettings.Voice{{Alias: "\u9ed8\u8ba4", ID: "voice-a"}}
	defaults.Speech.Instruction = "Read steadily."
	defaults.Speech.RequestTimeout = 5 * time.Second
	settings, err := runtimesettings.OpenWithDefaults(ctx, app.Auth.DB, defaults)
	if err != nil {
		t.Fatal(err)
	}
	app.Auth.Settings = settings
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, nil, 1, app.Log)
	app.Agents.SpeechRuntime = speech.NewRuntime(settings, cfg.SpeechHTTPURL, cfg.SpeechWSURL)
	t.Cleanup(app.Agents.SpeechRuntime.Close)

	chat, err := app.Agents.Create(ctx, "one", "\u8bed\u97f3\u9a8c\u6536", false)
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
	client := clarav1connect.NewCloudServiceClient(server.Client(), server.URL+apipath.Prefix+"/rpc")
	return fixture, &v1.StreamMessageSpeechRequest{ConversationId: chat.ID, MessageId: messageID}, client
}

func openSpeechStream(t *testing.T, ctx context.Context, client clarav1connect.CloudServiceClient, request *v1.StreamMessageSpeechRequest, token string) *connect.ServerStreamForClient[v1.StreamMessageSpeechResponse] {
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
