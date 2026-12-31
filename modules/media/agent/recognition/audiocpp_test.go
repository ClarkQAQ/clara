package recognition_test

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/channels/cloud/tools"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/media/agent/recognition"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/tool/audio"
	"clara/pkg/tool/tts"
)

func TestAudioCPPResumeAndChangeModel(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[]}`)
			return
		}
		if calls.Add(1) == 2 {
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"text":"`+r.FormValue("model")+`"}`)
	}))
	defer server.Close()
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.ASR, Provider: "audiocpp", Endpoint: server.URL, Model: "a",
		Price: "0.78", Limits: runtimesettings.ToolLimits{ASRSeconds: 1}})
	writeASRFixture(t, s, "/voice.wav")
	files := agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd}
	session := recognition.NewASRSession(s.ToolChannels, "one", runtimesettings.ToolLimits{})
	if _, err := session.Read(ctx, files, "voice.wav"); err == nil {
		t.Fatal("missing interruption")
	}
	for range 2 {
		got, err := session.Read(ctx, files, "voice.wav")
		if err != nil || got.Text != "aa" || got.DurationMS != 1001 || calls.Load() != 3 {
			t.Fatalf("resume: %+v calls=%d %v", got, calls.Load(), err)
		}
	}
	ch, err := s.ToolChannels.Resolve(ctx, "one", toolchannel.ASR)
	if err != nil {
		t.Fatal(err)
	}
	ch.Model = "b"
	if _, err := s.ToolChannels.Put(ctx, audit.Actor{Identity: "one"}, ch, nil); err != nil {
		t.Fatal(err)
	}
	got, err := session.Read(ctx, files, "voice.wav")
	if err != nil || got.Text != "bb" || calls.Load() != 5 {
		t.Fatalf("model change: %+v calls=%d %v", got, calls.Load(), err)
	}
}

func TestAudioCPPGenerateFileAndBillCompletedSegments(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	wav, err := audio.EncodeWAV([]byte{1, 0}, 22050)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"test","task":"tts","mode":"streaming"}]}`)
			return
		}
		io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1, 3:
			w.Header().Set("Content-Type", "audio/wav")
			w.Write(wav)
		case 2:
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"type\":\"speech.audio.delta\",\"audio\":\"AgA=\"}\n\n")
		case 4:
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"type\":\"speech.audio.delta\",\"audio\":\"AgA=\"}\n\ndata: {\"type\":\"speech.audio.done\"}\n\n")
		default:
			t.Error("unexpected replay")
		}
	}))
	defer server.Close()
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Speech, Provider: "audiocpp", Endpoint: server.URL, Model: "test",
		Price: "1", Limits: runtimesettings.ToolLimits{SpeechBytes: 6}})
	chat := agenttest.OrdinaryTest(t, s)
	if file, err := s.Speech.Synthesize(ctx, "one", chat.ID, "", "语音生成"); !errors.Is(err, tts.ErrUnavailable) || file != "" {
		t.Fatalf("partial: %q %v", file, err)
	}
	charge, err := s.DB.BillingCharge.Query().Only(ctx)
	if err != nil || charge.Quantity != 4 {
		t.Fatalf("partial charge %v %v", charge, err)
	}
	file, err := s.Speech.Synthesize(ctx, "one", chat.ID, "", "语音生成")
	if err != nil {
		t.Fatal(err)
	}
	data, err := s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: chat.ID}}).Read(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	out, err := audio.DecodeWAV(data)
	if err != nil || out.SampleRate != 22050 || !bytes.Equal(out.PCM, []byte{1, 0, 2, 0}) {
		t.Fatalf("file: %+v %v", out, err)
	}
}
