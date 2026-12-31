package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil"
	"clara/pkg/model"
)

func newTitleRelayTest(t *testing.T, handler http.HandlerFunc) (*Service, model.LanguageModel) {
	t.Helper()
	ctx := t.Context()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	if err := testutil.Account(ctx, database, "fixture", "fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	settings, err := runtimesettings.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	relay, err := New(database, auth.Service{DB: database, Settings: settings}, config.Env{}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(relay.Close)
	channel, err := relay.PutChannel(ctx, audit.Actor{}, Channel{Name: "fixture", Endpoint: upstream.URL, Enabled: true,
		Protocols: []string{"responses"}, Models: []string{"fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := relay.PutModel(ctx, audit.Actor{}, Model{ID: "fixture", InternalEnabled: true,
		Candidates: []Candidate{{ChannelID: channel.ID, Model: "fixture"}}}); err != nil {
		t.Fatal(err)
	}
	language, err := relay.AgentModel(ctx, "fixture", "fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	return relay, language
}

func setRelayTimeouts(t *testing.T, service *Service, header, idle time.Duration) {
	t.Helper()
	channels, err := service.Channels(t.Context())
	if err != nil || len(channels) != 1 {
		t.Fatalf("channels: %v", err)
	}
	channel := channels[0]
	channel.Limits.UpstreamHeaderTimeout = header
	channel.Limits.UpstreamIdleTimeout = idle
	if _, err := service.PutChannel(t.Context(), audit.Actor{}, channel); err != nil {
		t.Fatal(err)
	}
}

func nextTitleRelayTestLog(t *testing.T, service *Service, after int64) requestlog.Entry {
	t.Helper()
	return waitRequestLog(t, t.Context(), service.logs, func(entry requestlog.Entry) bool {
		return entry.Sequence > after && entry.Finished != 0
	})
}

func assertTitleRelayTestFailure(t *testing.T, entry requestlog.Entry, status int, code string) {
	t.Helper()
	if entry.Status != status || entry.State != "failed" {
		t.Fatalf("request log = %+v, want failed with HTTP %d", entry, status)
	}
	var attempts []requestlog.Attempt
	if err := json.Unmarshal(entry.Attempts, &attempts); err != nil {
		t.Fatal(err)
	}
	for _, attempt := range attempts {
		for _, failure := range attempt.Errors {
			if failure.Code == code {
				return
			}
		}
	}
	t.Fatalf("request attempts = %s, missing %q", entry.Attempts, code)
}

func TestConversationTitleRequestUsesProviderDeadline(t *testing.T) {
	const ordinaryTimeout = 60 * time.Millisecond
	call := model.Call{Prompt: []model.Message{model.NewUserMessage("\u9996\u6761\u6d88\u606f")}}
	for _, phase := range []string{"headers", "body"} {
		t.Run(phase, func(t *testing.T) {
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			service, language := newTitleRelayTest(t, func(w http.ResponseWriter, request *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if phase == "body" {
					w.(http.Flusher).Flush()
				}
				select {
				case started <- struct{}{}:
				case <-request.Context().Done():
					return
				}
				select {
				case <-release:
				case <-request.Context().Done():
					return
				}
				_, _ = io.WriteString(w, "{\"id\":\"resp_title\",\"object\":\"response\",\"status\":\"completed\",\"output\":[{\"id\":\"msg_title\",\"type\":\"message\",\"status\":\"completed\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"\u751f\u6210\u7684\u6807\u9898\"}]}]}")
			})
			setRelayTimeouts(t, service, ordinaryTimeout, ordinaryTimeout)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()

			ordinary := httptest.NewRecorder()
			ordinaryRequest := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses",
				strings.NewReader("{\"model\":\"fixture\",\"input\":\"\u9996\u6761\u6d88\u606f\"}"))
			service.execute(ordinary, ordinaryRequest, "fixture", true, nil)
			select {
			case <-started:
			default:
				t.Fatal("ordinary request did not reach upstream")
			}
			if ordinary.Code != http.StatusBadGateway {
				t.Fatalf("ordinary request status = %d, body = %s", ordinary.Code, ordinary.Body)
			}
			previous := nextTitleRelayTestLog(t, service, 0)
			assertTitleRelayTestFailure(t, previous, http.StatusBadGateway, "upstream_timeout")

			setRelayTimeouts(t, service, time.Second, ordinaryTimeout)
			title := make(chan error, 1)
			go func() {
				response, err := language.Generate(WithConversationTitleRequest(ctx), call)
				if err == nil && (response == nil || response.Content.Text() != "\u751f\u6210\u7684\u6807\u9898") {
					err = errors.New("missing title response")
				}
				title <- err
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("title request did not reach upstream")
			}
			select {
			case err := <-title:
				t.Fatalf("title request ended while upstream was stalled: %v", err)
			case <-time.After(2 * ordinaryTimeout):
				close(release)
			}
			if err := <-title; err != nil {
				t.Fatalf("title request: %v", err)
			}
			entry := nextTitleRelayTestLog(t, service, previous.Sequence)
			if entry.State != "succeeded" || entry.Status != http.StatusOK {
				t.Fatalf("title request log = %+v", entry)
			}
		})
	}
}

func TestConversationTitleRequestDistinguishesDeadlineFromCancel(t *testing.T) {
	for _, stop := range []string{"deadline", "cancel"} {
		t.Run(stop, func(t *testing.T) {
			started, stopped := make(chan struct{}), make(chan struct{})
			service, language := newTitleRelayTest(t, func(w http.ResponseWriter, request *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.(http.Flusher).Flush()
				close(started)
				<-request.Context().Done()
				close(stopped)
			})
			limit := 3 * time.Second
			if stop == "deadline" {
				limit = 400 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				requestCtx := WithoutRequestBodyLogging(WithConversationTitleRequest(ctx))
				_, err := language.Generate(requestCtx, model.Call{
					Prompt: []model.Message{model.NewUserMessage("\u9996\u6761\u6d88\u606f")},
				})
				result <- err
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("title request did not reach upstream")
			}
			if stop == "cancel" {
				cancel()
			}
			if err := <-result; err == nil || !errors.Is(err, ctx.Err()) {
				t.Fatalf("title request error = %v, context error = %v", err, ctx.Err())
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("upstream request was not canceled")
			}
			entry := nextTitleRelayTestLog(t, service, 0)
			if stop == "deadline" {
				assertTitleRelayTestFailure(t, entry, http.StatusGatewayTimeout, "conversation_title_timeout")
			} else if entry.State != "canceled" || entry.Status == http.StatusGatewayTimeout {
				t.Fatalf("canceled title request log = %+v", entry)
			}
		})
	}
}
