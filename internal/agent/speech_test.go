package agent

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara-cloud/ent"
	"clara-cloud/internal/config"
	"clara-cloud/internal/speech"
)

func TestStreamMessageSpeechReadsOwnedAssistantText(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	ordinary := ordinaryTest(t, s)
	clara, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	temporary, err := s.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u5bf9\u8bdd", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.CreateBulk(
		s.DB.Message.Create().SetKey("branch:reply").SetConversationID(ordinary.ID).SetTurnID("").SetRole("assistant").
			SetBody("\u8bf4\u660e\n\n<proposed_plan>\n## \u5b9e\u65bd\u65b9\u6848\n</proposed_plan>\n\n\u540e\u7eed").SetPlanProposal(true).SetCreatedAt(1),
		s.DB.Message.Create().SetKey("resident").SetConversationID(clara.ID).SetTurnID("").SetRole("assistant").SetBody("\u5e38\u9a7b\u56de\u590d").SetCreatedAt(1),
		s.DB.Message.Create().SetKey("temporary").SetConversationID(temporary.ID).SetTurnID("").SetRole("assistant").SetBody("\u4e34\u65f6\u56de\u590d").SetCreatedAt(1),
		s.DB.Message.Create().SetKey("user").SetConversationID(ordinary.ID).SetTurnID("").SetRole("user").SetBody("\u7528\u6237\u8f93\u5165").SetCreatedAt(2),
		s.DB.Message.Create().SetKey("blank").SetConversationID(ordinary.ID).SetTurnID("").SetRole("assistant").SetBody(" \t\n").SetCreatedAt(3),
		s.DB.Message.Create().SetKey("too-long").SetConversationID(ordinary.ID).SetTurnID("").SetRole("assistant").SetBody(strings.Repeat("\u754c", maxSpeechTextBytes/3+1)).SetCreatedAt(4),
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
	s.Speech = speech.New(config.Env{
		SpeechHTTPURL: upstream.URL, SpeechVoices: []string{"default:default_voice,warm:other_voice"},
		SpeechRequestTimeout: 2 * time.Second,
	})
	for _, tc := range []struct {
		conversationID, messageID, voice string
		want                             synthesis
	}{
		{ordinary.ID, "branch:reply", "warm", synthesis{"## \u5b9e\u65bd\u65b9\u6848", "other_voice"}},
		{clara.ID, "resident", "", synthesis{"\u5e38\u9a7b\u56de\u590d", "default_voice"}},
		{temporary.ID, "temporary", "", synthesis{"\u4e34\u65f6\u56de\u590d", "default_voice"}},
	} {
		var audio []byte
		err := s.StreamMessageSpeech(ctx, s.SpeechClient(), "one", tc.conversationID, tc.messageID, tc.voice, func(sampleRate int, pcm []byte) error {
			if sampleRate != 32000 {
				t.Fatalf("sample rate = %d", sampleRate)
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
		{"one", ordinary.ID, "blank", func(err error) bool { return errors.Is(err, ErrInvalid) }},
		{"one", ordinary.ID, "too-long", func(err error) bool { return errors.Is(err, ErrInvalid) }},
	} {
		err := s.StreamMessageSpeech(ctx, s.SpeechClient(), tc.accountID, tc.conversationID, tc.messageID, "", nil)
		if !tc.check(err) {
			t.Fatalf("unexpected error for %s/%s/%s: %v", tc.accountID, tc.conversationID, tc.messageID, err)
		}
	}
	if got := synthesisCalls.Load(); got != 3 {
		t.Fatalf("synthesis calls = %d, want 3", got)
	}
	files, _, err := s.Blobs.ListConversationFiles(ctx, "one", "", "", 10)
	if err != nil || len(files) != 0 {
		t.Fatalf("unexpected stored speech files: %+v, %v", files, err)
	}
}
