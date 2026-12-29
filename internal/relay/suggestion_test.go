package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/audit"
	"clara/internal/deviceagent"
	"clara/internal/logging"
	"clara/internal/setting"
	"clara/internal/testutil"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/klauspost/compress/zstd"
)

func desktopSuggestionModel(t *testing.T, s *Service) model.LanguageModel {
	t.Helper()
	ctx := t.Context()
	if err := testutil.Account(ctx, s.DB, "fixture", "fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/desktop/models" {
			fmt.Fprint(w, `{"default_alias":"coding","models":[{"alias":"coding","modalities":["text"],"reasoning_levels":[{"level":"high"}]}]}`)
			return
		}
		if r.Header.Get(appwire.PromptSuggestionHeader) == "predict" && r.Header.Get(appwire.SuggestionRouteHeader) == "" {
			t.Error("missing desktop prediction route")
		}
		s.ServeDesktopResponses(w, r, "fixture")
	}))
	t.Cleanup(cloud.Close)
	home := t.TempDir()
	state, _ := json.Marshal(deviceagent.Session{Account: "fixture", Device: "local", Token: "token", Instance: cloud.URL})
	if err := os.Mkdir(filepath.Join(home, "cloud"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "cloud", "state.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := (setting.Config{Home: home}).RefreshCloud(ctx)
	if err != nil {
		t.Fatal(err)
	}
	factory, err := cfg.Factory()
	if err != nil {
		t.Fatal(err)
	}
	language, err := factory(ctx, "coding")
	if err != nil {
		t.Fatal(err)
	}
	return language
}

func TestDesktopSuggestionDemo(t *testing.T) {
	s, _ := catalogCacheFixture(t)
	s.ModelDemo = true
	if err := testutil.Account(t.Context(), s.DB, "fixture", "fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	ctx := model.WithSuggestionRequest(t.Context(), &model.SuggestionRequest{Predict: true})
	out := desktopResponses(ctx, s, `{"model":"demo","input":"predict"}`)
	if out.Code != 200 || !strings.Contains(out.Body.String(), "Show me an example") {
		t.Fatalf("demo: %d %s", out.Code, out.Body)
	}
}

func TestDesktopSuggestionPrefix(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s := backupRelay(t, 3, "USD")
			type request map[string]json.RawMessage
			requests := make(chan request, 3)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(appwire.PromptSuggestionHeader) != "" || r.Header.Get(appwire.SuggestionRouteHeader) != "" {
					t.Error("sent desktop metadata upstream")
				}
				var req request
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				select {
				case requests <- req:
				default:
					t.Error("unexpected extra model request")
				}
				if protocol == "completions" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, `data: {"id":"chat","model":"primary","choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22,"prompt_tokens_details":{"cached_tokens":11}}}`+"\n\ndata: [DONE]\n\n")
				} else if string(req["stream"]) == "true" {
					writeResponsesFixture(w, "answer")
				} else {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"id":"resp_X","object":"response","status":"completed","model":"primary","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":20,"output_tokens":2,"total_tokens":22,"input_tokens_details":{"cached_tokens":11}}}`)
				}
			}))
			defer upstream.Close()
			ch, err := s.PutChannel(ctx, audit.Actor{}, Channel{Name: "fixture", Enabled: true, Endpoint: upstream.URL, Protocols: []string{protocol}, Models: []string{"primary"}})
			if err != nil {
				t.Fatal(err)
			}
			candidate := Candidate{ChannelID: ch.ID, Model: "primary"}
			_, err = s.PutModel(ctx, audit.Actor{}, Model{ID: "coding", InternalEnabled: true, Candidates: []Candidate{candidate}, Efforts: []string{"high"}})
			if err != nil {
				t.Fatal(err)
			}
			tool := core.NewAgentTool("lookup", "Look up a name", func(context.Context, struct{}, core.ToolCall) (core.ToolResponse, error) {
				t.Error("unexpected tool execution")
				return core.NewTextResponse(""), nil
			})
			agent := core.NewAgent(desktopSuggestionModel(t, s), core.WithTools(tool))
			for _, tc := range []struct {
				name         string
				key          *string
				params, want string
			}{
				{"unset", nil, `{"tool_choice":"required"}`, ""},
				{"supplied", new("client"), `{"tool_choice":"required"}`, `"client"`},
				{"overridden", new("client"), `{"tool_choice":"required","prompt_cache_key":"channel"}`, `"channel"`},
			} {
				t.Run(tc.name, func(t *testing.T) {
					ch.Parameters = &tc.params
					if _, err := s.PutChannel(ctx, audit.Actor{}, ch); err != nil {
						t.Fatal(err)
					}
					var source *core.SuggestionSource
					messages := []model.Message{model.NewDeveloperMessage("policy"), model.NewUserMessage("task")}
					call := core.AgentStreamCall{
						Messages:           messages,
						ProviderOptions:    model.ProviderOptions{ReasoningEffort: new(model.ReasoningEffortHigh), PromptCacheKey: tc.key},
						OnSuggestionSource: func(src *core.SuggestionSource) { source = src },
					}
					main, err := agent.Stream(ctx, call)
					if err != nil || source == nil {
						t.Fatalf("main: %v", err)
					}
					draft, usage, err := source.Predict(ctx)
					if err != nil || draft != "answer" || usage.CacheReadTokens != 11 || !usage.CacheReadReported {
						t.Fatalf("draft %q %+v %v", draft, usage, err)
					}
					call.Messages = append(main.Messages, model.NewUserMessage("next"))
					if _, err := agent.Stream(ctx, call); err != nil {
						t.Fatal(err)
					}
					if len(requests) != 3 {
						t.Fatalf("%d requests", len(requests))
					}
					var inputs [3][]json.RawMessage
					var tools string
					for i, choice := range []string{`"required"`, `"none"`, `"required"`} {
						req := <-requests
						if i == 0 {
							tools = string(req["tools"])
						}
						field, reasoning := "input", req["reasoning"]
						if protocol == "completions" {
							field, reasoning = "messages", req["reasoning_effort"]
						}
						if string(req["model"]) != `"primary"` || string(req["prompt_cache_key"]) != tc.want ||
							tools == "" || tools != string(req["tools"]) || string(req["tool_choice"]) != choice ||
							!strings.Contains(string(reasoning), `"high"`) || json.Unmarshal(req[field], &inputs[i]) != nil {
							t.Fatalf("request %d: %s", i, req)
						}
					}
					if len(inputs[0]) != 2 || len(inputs[1]) != 4 || len(inputs[2]) != 4 ||
						!reflect.DeepEqual(inputs[0], inputs[1][:2]) || !reflect.DeepEqual(inputs[1][:3], inputs[2][:3]) ||
						!strings.Contains(string(inputs[1][3]), "Predict") || !strings.Contains(string(inputs[2][3]), "next") {
						t.Fatalf("unexpected prefix: %s", inputs)
					}
				})
			}
		})
	}
}

func TestSuggestionKeepsActiveRoute(t *testing.T) {
	ctx := t.Context()
	s, ch := catalogCacheFixture(t)
	calls := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model, Input string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		calls <- req.Model
		if req.Input == "predict" {
			http.Error(w, "failed prediction", 503)
			return
		}
		writeResponsesFixture(w, "answer")
	}))
	defer upstream.Close()
	ch.Endpoint = upstream.URL
	if _, err := s.PutChannel(ctx, audit.Actor{}, ch); err != nil {
		t.Fatal(err)
	}
	if err := testutil.Account(ctx, s.DB, "fixture", "fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	value, err := s.PutModel(ctx, audit.Actor{}, Model{ID: "coding", InternalEnabled: true, Automatic: true, Candidates: []Candidate{{ChannelID: ch.ID, Model: "primary"}, {ChannelID: ch.ID, Model: "secondary"}}})
	if err != nil {
		t.Fatal(err)
	}
	send := func(kind, route string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/desktop/responses", strings.NewReader(`{"model":"coding","stream":true,"input":"`+kind+`"}`))
		req.Header.Set(appwire.PromptSuggestionHeader, kind)
		req.Header.Set(appwire.SuggestionRouteHeader, route)
		s.ServeDesktopResponses(w, req, "fixture")
		return w
	}
	main := send("source", "")
	route := main.Header().Get(appwire.SuggestionRouteHeader)
	if main.Code != 200 || route == "" || <-calls != "primary" {
		t.Fatalf("no source route: %d %s", main.Code, main.Body)
	}
	switched, err := s.SwitchTarget(ctx, audit.Actor{}, value.ID, 1, "", value.Revision)
	if err != nil {
		t.Fatal(err)
	}
	failed := send("predict", route)
	if failed.Code < 400 || len(calls) != 1 || <-calls != "primary" {
		t.Fatalf("prediction fallback: %d %s", failed.Code, failed.Body)
	}
	current, err := s.cachedModel(ctx, value.ID)
	if err != nil || current.Active != 1 || current.Revision != switched.Revision {
		t.Fatalf("changed active route: %+v %v", current, err)
	}
	next := send("source", "")
	if next.Code != 200 || <-calls != "secondary" {
		t.Fatalf("next turn: %d %s", next.Code, next.Body)
	}
}

func TestSuggestionRejectsChangedDestination(t *testing.T) {
	for _, change := range []string{"endpoint", "protocol", "cache-key"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			s := backupRelay(t, 3, "USD")
			var calls atomic.Int32
			var channel Channel
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					// Keep the candidate IDs intact while its source reply is in flight.
					next := channel
					switch change {
					case "endpoint":
						next.Endpoint += "/replacement"
					case "protocol":
						next.Protocols = []string{"completions"}
					case "cache-key":
						next.Parameters = new(`{"prompt_cache_key":"replacement"}`)
					}
					if _, err := s.PutChannel(ctx, audit.Actor{}, next); err != nil {
						t.Error(err)
					}
				}
				writeResponsesFixture(w, "answer")
			}))
			defer upstream.Close()
			var err error
			channel, err = s.PutChannel(ctx, audit.Actor{}, Channel{
				Name: "fixture", Enabled: true, Endpoint: upstream.URL, Protocols: []string{"responses"},
				Models: []string{"primary"}, Parameters: new(`{"prompt_cache_key":"source"}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.PutModel(ctx, audit.Actor{}, Model{ID: "coding", InternalEnabled: true, Candidates: []Candidate{{ChannelID: channel.ID, Model: "primary"}}}); err != nil {
				t.Fatal(err)
			}
			agent := core.NewAgent(desktopSuggestionModel(t, s))
			var source *core.SuggestionSource
			_, err = agent.Stream(ctx, core.AgentStreamCall{Prompt: "task", OnSuggestionSource: func(src *core.SuggestionSource) { source = src }})
			if err != nil || source == nil {
				t.Fatalf("source: %v", err)
			}
			draft, usage, err := source.Predict(ctx)
			if err == nil || draft != "" || usage != (model.Usage{}) || calls.Load() != 1 {
				t.Fatalf("changed destination was used: calls=%d draft=%q usage=%+v err=%v", calls.Load(), draft, usage, err)
			}
		})
	}
}

func TestSuggestionKeepsCodexContinuation(t *testing.T) {
	const reply = `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}`
	var sockets, frames, posts atomic.Int32
	s, _ := codexGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Session-Id") != "turn" {
			t.Error("changed session")
		}
		if r.Method == http.MethodPost {
			posts.Add(1)
			decoder, err := zstd.NewReader(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			defer decoder.Close()
			var request map[string]json.RawMessage
			if err := json.NewDecoder(decoder).Decode(&request); err != nil || string(request["prompt_cache_key"]) != `"turn"` ||
				!strings.Contains(string(request["input"]), "draft") || request["previous_response_id"] != nil || string(request["tool_choice"]) != `"none"` {
				t.Errorf("prediction: %s %v", request, err)
			}
			writeResponsesFixture(w, "suggestion")
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		sockets.Add(1)
		for {
			var frame struct {
				Previous string `json:"previous_response_id"`
				Key      string `json:"prompt_cache_key"`
				Input    []json.RawMessage
			}
			if wsjson.Read(r.Context(), conn, &frame) != nil {
				return
			}
			turn := frames.Add(1)
			if frame.Key != "turn" || len(frame.Input) != 1 || (turn == 2 && (frame.Previous != "resp_1" || !strings.Contains(string(frame.Input[0]), "next"))) {
				t.Errorf("turn %d: %+v", turn, frame)
			}
			_ = conn.Write(r.Context(), websocket.MessageText, fmt.Appendf(nil, `{"type":"response.done","response":{"id":"resp_%d","status":"completed","model":"gpt-5.4","output":[`+reply+`],"usage":{"total_tokens":8}}}`, turn))
		}
	})
	ctx := logging.WithRunID(t.Context(), "turn")
	send := func(kind, route, input string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/desktop/responses", strings.NewReader(`{"model":"coding","stream":true,"tool_choice":"auto","input":[`+input+`]}`))
		req.Header.Set(appwire.PromptSuggestionHeader, kind)
		req.Header.Set(appwire.SuggestionRouteHeader, route)
		w := httptest.NewRecorder()
		s.ServeDesktopResponses(w, req, "user")
		if w.Code != 200 {
			t.Fatalf("request %q: %d %s", kind, w.Code, w.Body)
		}
		return w
	}
	const first = `{"role":"user","content":"first"}`
	main := send("source", "", first)
	send("predict", main.Header().Get(appwire.SuggestionRouteHeader), first+","+reply+`,{"role":"user","content":"draft"}`)
	send("source", "", first+","+reply+`,{"role":"user","content":"next"}`)
	if sockets.Load() != 1 || frames.Load() != 2 || posts.Load() != 1 {
		t.Fatalf("sockets=%d frames=%d posts=%d", sockets.Load(), frames.Load(), posts.Load())
	}
}
