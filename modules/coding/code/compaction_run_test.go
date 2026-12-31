package coding

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

type compactionRunModel struct {
	fixtureModel
	summarize func(context.Context, model.Call) (*model.Response, error)
}

func (m compactionRunModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	return m.summarize(ctx, call)
}

func TestManualCompactionPreservesPendingBatch(t *testing.T) {
	m := compactionRunModel{}
	m.reply = func(model.Call) (*model.Response, error) { return demoText("previous answer"), nil }
	m.summarize = func(_ context.Context, call model.Call) (*model.Response, error) {
		for _, message := range call.Prompt {
			if strings.Contains(session.Text(message), "pending request") {
				return nil, errors.New("manual summary included a pending submission")
			}
		}
		return demoText("manual summary"), nil
	}
	c, _ := testHost(t, t.TempDir(), m)
	finish(t, c, prompt.Execute, "previous request")
	history, window := c.Session.PromptSnapshot()
	pending := []model.Message{model.NewUserMessage("pending request one"), model.NewUserMessage("pending request two")}
	data, err := c.Call(prompt.Execute).CaptureInput(t.Context(), pending[0])
	if err != nil {
		t.Fatal(err)
	}
	prepare := c.prepare(prompt.Execute, "", c.model, c.items, c.plan, true, preparation{compact: true})
	_, result, err := prepare(t.Context(), core.PrepareStepFunctionOptions{
		Messages: append(history, pending...), ContextState: window,
		Inputs: []core.InputSnapshot{{At: len(history), Data: data}},
	})
	if err != nil {
		t.Fatal(err)
	}
	n := len(result.History)
	if n < 3 || !strings.Contains(session.Text(result.History[n-3]), "manual summary") ||
		session.Text(result.History[n-2]) != "pending request one" || session.Text(result.History[n-1]) != "pending request two" {
		t.Fatalf("manual compaction lost or reordered pending inputs: %+v", result.History)
	}
}

func TestBackgroundCompactionAppliesBeforeToolContinuation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var summaries atomic.Int32
	var steps int
	m := compactionRunModel{}
	m.summarize = func(ctx context.Context, call model.Call) (*model.Response, error) {
		checkModelPrompts(t, jsonText(call.Prompt), 1, 0)
		if summaries.Add(1) == 1 {
			close(started)
		}
		for _, message := range call.Prompt {
			if session.Text(message) == "Check the plan." {
				t.Error("summary included pending submission")
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return demoText("Earlier work."), nil
		}
	}
	m.reply = func(call model.Call) (*model.Response, error) {
		checkModelPrompts(t, jsonText(call.Prompt), 1, 1)
		steps++
		switch steps {
		case 1:
			response := demoText("Earlier reply.")
			response.Usage = model.Usage{TotalTokens: 70_000}
			return response, nil
		case 2:
			select {
			case <-started:
				close(release)
			case <-ctx.Done():
				return nil, errors.New("background compaction did not overlap generation")
			}
			return toolReply("clara__plan__get", struct{}{}, steps), nil
		}
		var applied, original, result bool
		for _, message := range call.Prompt {
			if message.Metadata != nil && message.Metadata.Kind == "handoff" {
				applied = strings.Contains(session.Text(message), "Earlier work.")
			}
			original = original || session.Text(message) == "Check the plan."
			result = result || message.Role == model.MessageRoleTool
		}
		if !original || !result {
			return nil, errors.New("lost the new request or completed tool result")
		}
		if !applied {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return toolReply("clara__plan__get", struct{}{}, steps), nil
		}
		return demoText("Done."), nil
	}
	c, _ := testHost(t, t.TempDir(), m)
	configureModelPrompts(c)
	profile := c.Host.Config.Models["fixture"]
	profile.ContextWindow = 100_000
	profile.Compaction = setting.Compaction{KeepRecentTokens: new(int64(1))}
	c.Host.Config.Models["fixture"] = profile
	if err := c.ChangeModel(ctx, "fixture", ""); err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "Prior question.")
	if got := finish(t, c, prompt.Execute, "Check the plan."); got.Response.Content.Text() != "Done." || summaries.Load() != 1 {
		t.Fatalf("unexpected result or summary count %d", summaries.Load())
	}
}

func TestCompactionRecoveryKeepsPendingBatch(t *testing.T) {
	for _, variant := range []string{"overflow", "early-length"} {
		t.Run(variant, func(t *testing.T) {
			steps := 0
			m := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
				steps++
				switch steps {
				case 1:
					return demoText("Prior response."), nil
				case 2:
					if variant == "overflow" {
						return nil, &model.ProviderError{StatusCode: 400, Message: "context_length_exceeded"}
					}
					response := demoText("Discard this partial response")
					response.FinishReason = model.FinishReasonLength
					response.Usage.OutputTokens = 10
					return response, nil
				case 3:
					var kept []string
					for _, message := range call.Prompt {
						if message.Metadata != nil && message.Metadata.Kind == "handoff" {
							kept = append(kept, "handoff")
						} else if text := session.Text(message); text == "one" || text == "two" || strings.Contains(text, "Discard this") {
							kept = append(kept, text)
						}
					}
					if strings.Join(kept, "/") != "handoff/one/two" {
						return nil, errors.New("incorrect recovery order: " + strings.Join(kept, "/"))
					}
					return demoText("Recovered."), nil
				default:
					return nil, errors.New("unexpected replay")
				}
			}}
			c, _ := testHost(t, t.TempDir(), m)
			profile := c.Host.Config.Models["fixture"]
			profile.ContextWindow, profile.MaxOutputTokens = 100_000, 1000
			c.Host.Config.Models["fixture"] = profile
			if err := c.ChangeModel(t.Context(), "fixture", ""); err != nil {
				t.Fatal(err)
			}
			finish(t, c, prompt.Execute, "First")
			call := c.Call(prompt.Execute)
			call.Messages = []model.Message{model.NewUserMessage("one"), model.NewUserMessage("two")}
			run, err := c.Session.Start(t.Context(), call)
			if err != nil {
				t.Fatal(err)
			}
			result, err := run.Wait(t.Context())
			if err != nil || steps != 3 || result.Response.Content.Text() != "Recovered." {
				t.Fatalf("failed to recover after %d steps: %v", steps, err)
			}
			turns, err := c.Store.Turns()
			if err != nil || len(turns) != 2 {
				t.Fatalf("unexpected saved turns %d: %v", len(turns), err)
			}
			for _, cell := range turns[1].Cells {
				if strings.Contains(cell.Text, "Discard this") {
					t.Fatal("partial response survived recovery")
				}
			}
		})
	}
}

func TestCodeBackgroundSummaryAfterReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	release := make(chan struct{})
	var summaries atomic.Int32
	steps := 0
	m := compactionRunModel{}
	m.summarize = func(ctx context.Context, call model.Call) (*model.Response, error) {
		summaries.Add(1)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return demoText("late Code summary"), nil
		}
	}
	m.reply = func(call model.Call) (*model.Response, error) {
		steps++
		if steps == 3 {
			var text string
			for _, msg := range call.Prompt {
				text += session.Text(msg)
			}
			for _, part := range []string{"late Code summary", "original reply", "second request", "new submission"} {
				if !strings.Contains(text, part) {
					return nil, errors.New("lost " + part)
				}
			}
		}
		response := demoText("original reply")
		response.Usage = model.Usage{TotalTokens: 70000}
		return response, nil
	}
	c, _ := testHost(t, t.TempDir(), m)
	profile := c.Host.Config.Models["fixture"]
	profile.ContextWindow = 100000
	profile.Compaction = setting.Compaction{KeepRecentTokens: new(int64(1))}
	c.Host.Config.Models["fixture"] = profile
	if err := c.ChangeModel(ctx, "fixture", ""); err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "old request")
	finish(t, c, prompt.Execute, "second request")
	close(release)
	for {
		w, err := prompt.LoadWindow(c.Session.ContextState())
		if err != nil || w.Summary == nil {
			t.Fatal("no background checkpoint", err)
		}
		if w.Summary.Text != "" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	finish(t, c, prompt.Execute, "new submission")
	if summaries.Load() != 1 || steps != 3 {
		t.Fatalf("summary=%d steps=%d", summaries.Load(), steps)
	}
}
