package recognition_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/channels/cloud/tools"
	chats "clara/internal/selected/chat/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/media/agent/recognition"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/model"
	"clara/pkg/tool/asr"
	"clara/pkg/tool/audio"
	"clara/pkg/tool/media"
)

const asrFixtureResult = `{"request_id":"test","text":"Test transcript","duration_ms":1001}`

func writeASRFixture(t *testing.T, s *agent.Service, name string) {
	t.Helper()
	data, err := audio.EncodeWAV(make([]byte, 32032), 16000)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Write(t.Context(), "one", name, data, 0600, false, false); err != nil {
		t.Fatal(err)
	}
}

func TestASRToolSharesRecognitionWithChild(t *testing.T) {
	ctx := t.Context()
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, asrFixtureResult)
	}))
	defer upstream.Close()
	s := agenttest.New(t)
	j := turnstate.Job{Identity: turnstate.Identity{Kind: "ordinary", Account: "one"}}
	if _, _, err := s.Tools.PrepareTools(ctx, &j); err != nil || j.ASR != nil {
		t.Fatalf("unexpected unconfigured ASR: %v, %v", j.ASR, err)
	}
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.ASR, Provider: "deepseek", Endpoint: upstream.URL, Price: "3.6", Limits: runtimesettings.ToolLimits{ASRBytes: 40000, ASRSeconds: 2}})
	chat := agenttest.OrdinaryTest(t, s)
	writeASRFixture(t, s, "/clip.wav")
	sent, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "Transcribe the audio", Paths: []string{"/clip.wav"}, Mode: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	name := agenttest.SubmittedFilePath(t, s, sent.MessageID, 0)
	language := &agenttest.InputImageCapture{Modalities: []string{"text"}}
	language.Reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1, 3:
			if !agenttest.PromptTool(call, media.ASRName) || agenttest.PromptTool(call, "clara__speech__generate") {
				t.Fatal("ASR should be available independently of speech synthesis")
			}
			for _, item := range call.Tools {
				if item.GetName() == media.ASRName {
					description := item.(model.FunctionTool).Description
					agenttest.RequirePromptText(t, description, "16-bit PCM WAV", "Ogg Opus", "40000 bytes", "2 seconds", "duration_ms", "billed")

				}
			}
			return agenttest.KnowledgeFixtureCall(t, media.ASRName, map[string]any{"path": name}), nil
		case 2, 4:
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, media.ASRName), `"text":"Test transcript"`, `"duration_ms":1001`)
			if step == 2 {
				return agenttest.KnowledgeFixtureCall(t, "clara__subagent__spawn", map[string]any{"wait": true, "name": "review", "role": "researcher", "task": "Review the same recording"}), nil
			}
		}
		return agenttest.ResidentTextStream("Reviewed"), nil
	}
	s.Model = language
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 5 || requests.Load() != 1 {
		t.Fatalf("model calls = %d, ASR requests = %d", len(language.Calls), requests.Load())
	}
	log, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("asr")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var usage requestlog.Usage
	if json.Unmarshal(log.Usage, &usage) != nil || usage.Unit != "second" || usage.Quantity == nil || *usage.Quantity != 2 || log.Amount == nil || *log.Amount != "0.002" {
		t.Fatalf("unexpected ASR charge: %+v", log)
	}
}

func TestASRDictationAndFileSegmentsUseSelectedChannel(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, `{"request_id":"ok","text":"one","duration_ms":1000}`)
	}))
	defer server.Close()
	recording, err := audio.EncodeWAV(make([]byte, 2*8000*2), 8000)
	if err != nil {
		t.Fatal(err)
	}
	limits := runtimesettings.ToolLimits{ASRBytes: len(recording), ASRSeconds: 1}
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.ASR, Provider: "deepseek", Endpoint: server.URL, Limits: limits})
	if _, err := s.Recognition.RecognizeSpeech(ctx, "one", recording); !errors.Is(err, asr.ErrTooLong) {
		t.Fatalf("overlong dictation: %v", err)
	}
	if _, err := s.Recognition.RecognizeSpeech(ctx, "one", append(recording, 0)); !errors.Is(err, asr.ErrTooLarge) {
		t.Fatalf("oversize dictation: %v", err)
	}
	if err := s.Blobs.Write(ctx, "one", "/clip.wav", recording, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	files := agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd}
	session := recognition.NewASRSession(s.ToolChannels, "one", limits)
	if result, err := session.Read(ctx, files, "clip.wav"); err != nil || result.Text != "oneone" || calls.Load() != 2 {
		t.Fatalf("segmented transcript: %+v calls=%d err=%v", result, calls.Load(), err)
	}
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.ASR, Provider: "deepseek", Endpoint: server.URL})
	if result, err := session.Read(ctx, files, "clip.wav"); err != nil || result.Text != "one" || calls.Load() != 3 {
		t.Fatalf("switched channel: %+v calls=%d err=%v", result, calls.Load(), err)
	}
}

func TestASRSharedAudioRechecksAccessAndSettlesAfterCancel(t *testing.T) {
	ctx := t.Context()
	uploaded, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if requests.Add(1) == 1 {
			close(uploaded)
			<-release
		}
		io.WriteString(w, asrFixtureResult)
	}))
	defer upstream.Close()
	s := agenttest.New(t)
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.ASR, Provider: "deepseek", Endpoint: upstream.URL, Price: "3.6"})
	if err := s.DB.Account.UpdateOneID("two").SetBillingBalance("1").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Mkdir(ctx, "one", "/shared", 0700, false); err != nil {
		t.Fatal(err)
	}
	writeASRFixture(t, s, "/shared/clip.wav")
	entry, err := s.Blobs.Stat(ctx, "one", "/shared")
	if err != nil {
		t.Fatal(err)
	}
	sharefixture.Join(t, ctx, s.Blobs, "one", "two", sharing.ShareTarget{EntryID: entry.ID}, blob.ShareViewer)
	name := path.Join(agentfs.SharedRoot, entry.ID, "clip.wav")
	files := agentfs.Files{Store: s.Blobs, Account: "two", Cwd: agentfs.DefaultCwd}
	session := recognition.NewASRSession(s.ToolChannels, "two", runtimesettings.ToolLimits{})
	read := func(ctx context.Context) error {
		_, err := session.Read(ctx, files, name)
		return err
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- read(work) }()
	select {
	case <-uploaded:
	case err := <-done:
		close(release)
		t.Fatalf("ASR returned before upload: %v", err)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("ASR upload did not complete")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("canceled ASR = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("canceled reader waited for settlement")
	}
	close(release)
	if err := read(ctx); err != nil || requests.Load() != 1 {
		t.Fatalf("reused recognition = %v, requests = %d", err, requests.Load())
	}
	if !(turnstate.Job{Resources: turnstate.Resources{ASR: session}}).PrivateFilesUsed(false) {
		t.Fatal("shared audio did not mark the run private")
	}
	row, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("asr")).Only(ctx)
	if err != nil || row.Amount == nil || *row.Amount != "0.002" || row.AccountID != "two" {
		t.Fatalf("background ASR charge = %+v, %v", row, err)
	}
	if err := s.Blobs.RemoveMember(ctx, "one", entry.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if err := read(ctx); !errors.Is(err, fs.ErrNotExist) || requests.Load() != 1 {
		t.Fatalf("revoked cached audio = %v, requests = %d", err, requests.Load())
	}
}

func TestASRRetryResumesAtFailedSegment(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1:
			io.WriteString(w, `{"request_id":"part-1","text":"你好","duration_ms":120000}`)
		case 2:
			http.Error(w, "busy", http.StatusTooManyRequests)
		default:
			io.WriteString(w, `{"request_id":"part-2","text":"世界","duration_ms":1000}`)
		}
	}))
	defer server.Close()
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.ASR, Provider: "deepseek", Endpoint: server.URL, Price: "0.78"})
	cfg := runtimesettings.Defaults()
	cfg.Overrides.AudioBytes = 4 << 20
	limits, err := runtimesettings.OpenWithDefaults(ctx, s.DB, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.Blobs.UseRuntimeSettings(limits)
	data, err := audio.EncodeWAV(make([]byte, 121*8000*2), 8000)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Blobs.Write(ctx, "one", "/dictation.wav", data, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	session := recognition.NewASRSession(s.ToolChannels, "one", runtimesettings.ToolLimits{})
	files := agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd}
	if _, err = session.Read(ctx, files, "dictation.wav"); err == nil || !strings.Contains(err.Error(), "120000 ms") {
		t.Fatalf("missing continuation position: %v", err)
	}
	for range 2 {
		result, err := session.Read(ctx, files, "dictation.wav")
		if err != nil || result.Text != "你好世界" || result.DurationMS != 121000 || calls.Load() != 3 {
			t.Fatalf("result=%+v calls=%d err=%v", result, calls.Load(), err)
		}
	}
}
