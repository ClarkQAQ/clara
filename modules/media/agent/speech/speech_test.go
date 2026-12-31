package speech_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	speechtools "clara/internal/selected/media/agent/speech"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/tts"
)

func TestMessageSpeechTextSkipsInteractiveBlocks(t *testing.T) {
	const html = "```clara-html Preview\n<style>body{color:red}</style>\n```"
	const example = "````markdown\n" + html + "\n````"
	const code = "```html\n<button>Press</button>\n```"
	for _, test := range []struct{ name, body, want string }{
		{"only preview", html, ""},
		{"mixed", "Before\n" + html + "\nMiddle\n  ~~~CLARA-UI\r\n{}\r\n  ~~~~\r\nAfter", "Before\nMiddle\nAfter"},
		{"longer fence", "Intro\n````clara-html\n```\n~~~\nignored\n````\nEnd", "Intro\nEnd"},
		{"unfinished", "Intro\n```clara-ui\n{", "Intro"},
		{"oversize source", "Intro\n```clara-html\n" + strings.Repeat("x", 16000) + "\n```", "Intro"},
		{"nested example", example, example},
		{"regular HTML", code, code},
		{"inline", "Use `clara-ui`.", "Use `clara-ui`."},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := speechtools.MessageSpeechText(&ent.Message{Role: "assistant", Body: test.body}); got != test.want {
				t.Fatalf("speech = %q, want %q", got, test.want)
			}
		})
	}
}

func TestStreamMessageSpeechReadsOwnedAssistantText(t *testing.T) {
	const residentText = "Literal text\n```clara-ui\n{}\n```"
	longReply := "Hello " + strings.Repeat("界", 6000) + " world"
	s := agenttest.New(t)
	ctx := t.Context()
	ordinary := agenttest.OrdinaryTest(t, s)
	clara, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	temporary, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u5bf9\u8bdd", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.CreateBulk(
		s.DB.Message.Create().SetKey("branch:reply").SetConversationID(ordinary.ID).SetTurnID("").SetRole("assistant").
			SetBody("\u8bf4\u660e\n\n<proposed_plan>\n## \u5b9e\u65bd\u65b9\u6848\n</proposed_plan>\n\n\u540e\u7eed").SetPlanProposal(true).SetCreatedAt(1),
		s.DB.Message.Create().SetKey("resident").SetConversationID(clara.ID).SetTurnID("").SetRole("assistant").SetBody(residentText).SetDeliveryState("delivered").SetCreatedAt(1),
		s.DB.Message.Create().SetKey("temporary").SetConversationID(temporary.ID).SetTurnID("").SetRole("assistant").SetBody("\u4e34\u65f6\u56de\u590d\n```clara-ui\n{}\n```").SetCreatedAt(1),
		s.DB.Message.Create().SetKey("user").SetConversationID(ordinary.ID).SetTurnID("").SetRole("user").SetBody("\u7528\u6237\u8f93\u5165").SetCreatedAt(2),
		s.DB.Message.Create().SetKey("blank").SetConversationID(ordinary.ID).SetTurnID("").SetRole("assistant").SetBody(" \t\n").SetCreatedAt(3),
		s.DB.Message.Create().SetKey("too-long").SetConversationID(ordinary.ID).SetTurnID("").SetRole("assistant").SetBody(longReply).SetCreatedAt(4),
	).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	var synthesisCalls atomic.Int32
	type synthesis struct{ text, voice string }
	requests := make(chan synthesis, 3)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		synthesisCalls.Add(1)
		select {
		case requests <- synthesis{r.FormValue("text"), r.FormValue("voice_id")}:
		default:
			t.Error("unexpected synthesis call")
		}
		w.Header().Set("Content-Type", "audio/pcm")
		w.Header().Set("X-Sample-Rate", "32000")
		_, _ = w.Write([]byte{1, 0, 2, 0})
	}))
	t.Cleanup(upstream.Close)
	agenttest.EnableTestSpeech(t, s, upstream.URL)
	session, err := s.Speech.SpeechSession(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		conversationID, messageID, voice string
		want                             synthesis
	}{
		{ordinary.ID, "branch:reply", "warm", synthesis{"## \u5b9e\u65bd\u65b9\u6848", "other_voice"}},
		{clara.ID, "resident", "", synthesis{residentText, "default_voice"}},
		{temporary.ID, "temporary", "", synthesis{"\u4e34\u65f6\u56de\u590d", "default_voice"}},
	} {
		var audio []byte
		err := session.StreamMessageSpeech(ctx, tc.conversationID, tc.messageID, tc.voice, func(sampleRate int, pcm []byte, waitForCompletion bool) error {
			if sampleRate != 32000 || !waitForCompletion {
				t.Fatalf("sample rate = %d, wait for completion = %t", sampleRate, waitForCompletion)
			}
			audio = append(audio, pcm...)
			return nil
		})
		if err != nil || !bytes.Equal(audio, []byte{1, 0, 2, 0}) {
			t.Fatalf("%s audio = %v, error = %v", tc.messageID, audio, err)
		}
		select {
		case got := <-requests:
			if got != tc.want {
				t.Fatalf("request = %+v, want %+v", got, tc.want)
			}
		default:
			t.Fatal("synthesis request was not received")
		}
	}
	for _, tc := range []struct {
		accountID, conversationID, messageID string
		check                                func(error) bool
	}{
		{"two", ordinary.ID, "branch:reply", ent.IsNotFound},
		{"one", clara.ID, "branch:reply", ent.IsNotFound},
		{"one", ordinary.ID, "missing", ent.IsNotFound},
		{"one", ordinary.ID, "user", ent.IsNotFound},
		{"one", ordinary.ID, "blank", func(err error) bool { return errors.Is(err, host.ErrInvalid) }},
	} {
		session, err := s.Speech.SpeechSession(ctx, tc.accountID)
		if err != nil {
			t.Fatal(err)
		}
		err = session.StreamMessageSpeech(ctx, tc.conversationID, tc.messageID, "", nil)
		if !tc.check(err) {
			t.Fatalf("unexpected error for %s/%s/%s: %v", tc.accountID, tc.conversationID, tc.messageID, err)
		}
	}
	if got := synthesisCalls.Load(); got != 3 {
		t.Fatalf("synthesis calls = %d, want 3", got)
	}
	var samples int
	err = session.StreamMessageSpeech(ctx, ordinary.ID, "too-long", "", func(rate int, pcm []byte, wait bool) error {
		if rate != 32000 || wait {
			t.Fatalf("unexpected multi-segment metadata: rate %d, wait %t", rate, wait)
		}
		samples += len(pcm) / 2
		return nil
	})
	if err != nil || samples != 4 || len(requests) != 2 {
		t.Fatalf("multi-segment playback: samples %d, requests %d, error %v", samples, len(requests), err)
	}
	first, second := <-requests, <-requests
	if len(first.text) > 16000 || first.text+second.text != longReply {
		t.Fatal("text was lost or split across a UTF-8 character")
	}
	playback, cancel := context.WithCancel(ctx)
	defer cancel()
	err = session.StreamMessageSpeech(playback, ordinary.ID, "too-long", "", func(int, []byte, bool) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(requests) != 1 {
		t.Fatalf("cancel should stop subsequent speech requests: %d requests, %v", len(requests), err)
	}
	files, _, err := s.Blobs.ListConversationFiles(ctx, "one", "", "", 10)
	if err != nil || len(files) != 0 {
		t.Fatalf("unexpected stored speech files: %+v, %v", files, err)
	}
}

func TestSpeechToolDoesNotAdvertiseDelivery(t *testing.T) {
	s := agenttest.New(t)
	for _, kind := range []string{"ordinary", "clara"} {
		description := s.Speech.SpeechTool(turnstate.Job{Identity: turnstate.Identity{Kind: kind}}, toolchannel.Channel{}).Info().Description
		if strings.Contains(description, "clara__message__send") || strings.Contains(description, "file_send") {
			t.Errorf("%s speech tool refers to optional delivery tools: %s", kind, description)
		}
	}
}

func TestSpeechSegmentsFollowSelectedChannel(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	for _, test := range []struct {
		limit int
		want  string
	}{{6, "语音|测试"}, {0, "语音测试"}} {
		agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Speech, Provider: "deepseek", Limits: runtimesettings.ToolLimits{SpeechBytes: test.limit}})
		session, err := s.Speech.SpeechSession(ctx, "one")
		if err != nil {
			t.Fatal(err)
		}
		var parts []string
		err = session.Generate(ctx, "", "语音测试", func(part string) (int64, error) {
			parts = append(parts, part)
			return int64(len([]rune(part))), nil
		})
		if err != nil || strings.Join(parts, "|") != test.want {
			t.Fatalf("segment limit %d: %v, %v", test.limit, parts, err)
		}
	}
}

func TestSpeechToolBillsCompletedSegmentsAndRechecksAvailability(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/pcm")
		if calls.Add(1) == 2 {
			w.Header().Set("Content-Length", "4")
		}
		_, _ = w.Write([]byte{1, 0})
	}))
	t.Cleanup(upstream.Close)
	s := agenttest.New(t)
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Speech, Provider: "deepseek", Endpoint: upstream.URL, Price: "0.5"})
	j := turnstate.Job{
		Identity: turnstate.Identity{Kind: "ordinary", Account: "one", Conversation: agenttest.OrdinaryTest(t, s).ID},
	}
	tools, _, err := s.Tools.PrepareTools(ctx, &j)
	if err != nil {
		t.Fatal(err)
	}
	var generate tool.Tool
	for _, item := range tools {
		if item.Info().Name == "clara__speech__generate" {
			generate = item
		}
	}
	if generate == nil || !strings.Contains(generate.Info().Description, "海星, 暗潮") {
		t.Fatal("clara__speech__generate must advertise the selected channel's aliases")
	}
	call := model.ToolCall{Name: "clara__speech__generate", Input: `{"text":"` + strings.Repeat("文", 5001) + `"}`}
	if _, err := generate.Run(ctx, call); !errors.Is(err, tts.ErrUnavailable) {
		t.Fatalf("incomplete synthesis error = %v", err)
	}
	charge, err := s.DB.BillingCharge.Query().Only(ctx)
	if err != nil || charge.Quantity != 10000 || charge.Amount != "0.5" || charge.BalanceAfter != "0.5" {
		t.Fatalf("charge = %v, error = %v", charge, err)
	}
	entry, err := s.DB.RequestLog.Get(ctx, charge.ID)
	if err != nil || entry.State != "interrupted" || entry.Tokens != nil {
		t.Fatalf("log = %v, error = %v", entry, err)
	}
	files, _, err := s.Blobs.ListConversationFiles(ctx, "one", "", "", 10)
	if err != nil || len(files) != 0 {
		t.Fatalf("partial output files = %v, error = %v", files, err)
	}
	channel, err := s.ToolChannels.Resolve(ctx, "one", toolchannel.Speech)
	if err != nil {
		t.Fatal(err)
	}
	channel.Enabled = false
	if _, err := s.ToolChannels.Put(ctx, audit.Actor{Identity: "one"}, channel, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := generate.Run(ctx, call); !errors.Is(err, tts.ErrNotConfigured) || calls.Load() != 2 {
		t.Fatalf("disabled speech reached upstream, calls = %d, error = %v", calls.Load(), err)
	}
}
