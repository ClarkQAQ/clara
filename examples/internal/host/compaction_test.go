package host_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"strings"
	"testing"

	"clara/examples/internal/demo"
	"clara/examples/internal/host"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestExampleWindowRecovery(t *testing.T) {
	for _, reason := range []string{"successful overflow", "rejected", "early length"} {
		t.Run(reason, func(t *testing.T) {
			flags := flag.NewFlagSet("example", flag.ContinueOnError)
			compact := host.CompactionFlags(flags)
			if err := flags.Parse([]string{"-context-window", "100000", "-reserve-tokens", "10000", "-background-tokens", "0", "-keep-recent-tokens", "100", "-max-output-tokens", "5000"}); err != nil {
				t.Fatal(err)
			}
			if compact.BlockingThreshold() != 90000 || compact.Policy.BackgroundTokens != 0 || compact.Policy.KeepRecentTokens != 100 {
				t.Fatalf("invalid policy: %+v", compact)
			}
			config, err := host.Local(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			config.Compact = *compact
			config.Store = core.NewMemoryStore()
			var requests, summaries int
			config.Model = demo.Model{Reply: func(_ context.Context, call model.Call) (model.Response, error) {
				raw, _ := json.Marshal(call.Prompt)
				body := string(raw)
				if len(call.Tools) == 0 {
					summaries++
					if strings.Contains(body, "second submission") || !strings.Contains(body, "previous answer") {
						return model.Response{}, errors.New("incorrect summary cut")
					}
					return demo.Text("summary evidence"), nil
				}
				requests++
				if requests == 1 {
					response := demo.Text("previous answer")
					if reason == "successful overflow" {
						response.Usage = model.Usage{InputTokens: 90000, CacheReadTokens: 10001, OutputTokens: 1, TotalTokens: 100002}
					}
					return response, nil
				}
				if requests == 2 && reason != "successful overflow" {
					if reason == "rejected" {
						return model.Response{}, &model.ProviderError{ContextTooLargeErr: true}
					}
					return model.Response{FinishReason: model.FinishReasonLength, Usage: model.Usage{OutputTokens: 250}}, nil
				}
				if !strings.Contains(body, "summary evidence") || strings.Count(body, "second submission") != 1 {
					return model.Response{}, errors.New("missing handoff or unexpected pending submission")
				}
				return demo.Text("final answer"), nil
			}}
			ctx := t.Context()
			id := ""
			for _, text := range []string{"first submission", "second submission"} {
				conversation, err := host.Open(ctx, config, id)
				if err != nil {
					t.Fatal(err)
				}
				id = conversation.Session.ID()
				run, err := conversation.Start(ctx, prompt.Execute, text)
				if err == nil {
					_, err = run.Wait(ctx)
				}
				if err = errors.Join(err, conversation.Close(ctx)); err != nil {
					t.Fatal(err)
				}
			}
			want := 3
			if reason == "successful overflow" {
				want = 2
			}
			if requests != want || summaries != 1 {
				t.Fatalf("requests=%d summaries=%d", requests, summaries)
			}
		})
	}
}
