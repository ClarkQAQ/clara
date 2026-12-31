package code

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/util/id"
)

func usageEvent(sequence uint64, run string, usage model.Usage) core.Event {
	body, _ := json.Marshal(model.Response{Usage: usage})
	return core.Event{Sequence: sequence, RunID: run, Kind: "step.completed", Data: body}
}

func TestReportedTokensUsesDisjointCountersWhenTotalMissing(t *testing.T) {
	for _, tc := range []struct {
		usage model.Usage
		want  int64
	}{
		{model.Usage{TotalTokens: 15, InputTokens: 4, CacheReadTokens: 7, OutputTokens: 6}, 15},
		{model.Usage{InputTokens: 4, CacheReadTokens: 7, OutputTokens: 6, ReasoningTokens: 5}, 17},
		{model.Usage{TotalTokens: -1, InputTokens: -1, OutputTokens: 6}, 6},
		{model.Usage{InputTokens: math.MaxInt64 - 1, OutputTokens: 5}, math.MaxInt64},
		{model.Usage{ReasoningTokens: 5}, 0},
	} {
		if got := ReportedTokens(tc.usage); got != tc.want {
			t.Fatalf("reported tokens for %+v = %d, want %d", tc.usage, got, tc.want)
		}
	}
}

func TestCacheUsageAggregatesWeightedRoundsAndResumes(t *testing.T) {
	meta := Meta{Project: "/project"}
	first := []core.Event{
		{Sequence: 1, RunID: "run_one", Kind: "run.started"},
		usageEvent(2, "run_one", model.Usage{InputTokens: 20, CacheReadTokens: 80, TotalTokens: 110, OutputTokens: 10, CacheReadReported: true}),
		usageEvent(3, "run_one", model.Usage{InputTokens: 900, CacheReadTokens: 0, TotalTokens: 910, OutputTokens: 10, CacheReadReported: true}),
	}
	collectUsage(&meta, first)
	if rate, ok := meta.RoundCache.Efficiency(); !ok || rate != 8 {
		t.Fatal("round must weight input tokens, not average rates", rate, ok)
	}
	before := meta
	collectUsage(&meta, first)
	if !reflect.DeepEqual(meta, before) {
		t.Fatal("replayed events counted twice")
	}
	collectUsage(&meta, []core.Event{{Sequence: 4, RunID: "run_two", Kind: "run.started"}})
	if _, ok := meta.RoundCache.Efficiency(); ok {
		t.Fatal("new round retained old usage")
	}
	collectUsage(&meta, []core.Event{usageEvent(5, "run_two", model.Usage{CacheReadTokens: 1000, TotalTokens: 1000, CacheReadReported: true}), {Sequence: 6, RunID: "run_two", Kind: "run.cancelled"}})
	if rate, _ := meta.RoundCache.Efficiency(); rate != 100 {
		t.Fatal("cancel lost accepted usage")
	}
	if rate, _ := meta.SessionCache.Efficiency(); rate != 54 {
		t.Fatal("session weighted efficiency", rate)
	}
	store := New(t.TempDir(), meta)
	state := core.State{ID: id.New("session"), Revision: 1}
	if err := store.Save(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	before = store.Meta()
	if err := store.RecordSuggestionUsage(t.Context(), model.Usage{InputTokens: 90, OutputTokens: 10, CacheReadReported: true}); err != nil {
		t.Fatal(err)
	}
	if rate, ok := store.Meta().SuggestionCache.Efficiency(); !ok || rate != 0 {
		t.Fatal("explicit cache miss lost", rate, ok)
	}
	if err := store.RecordSuggestionUsage(t.Context(), model.Usage{InputTokens: 10, OutputTokens: 5}); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Meta().SuggestionCache.Efficiency(); ok || store.Meta().Updated != before.Updated {
		t.Fatal("missing cache report or session timestamp changed")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := Open(store.home, state.ID, meta.Project)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if got := resumed.Meta(); got.SuggestionCache.Requests != 2 || got.SuggestionUsage.TotalTokens != 115 || got.TotalUsage != before.TotalUsage {
		t.Fatal("prediction counters not persisted separately", got.SuggestionUsage)
	}
	if resumed.Meta().SessionCache != meta.SessionCache || resumed.Meta().RoundCache != meta.RoundCache {
		t.Fatal("cache counters not persisted")
	}
	fork, err := resumed.Fork(t.Context(), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer fork.Close()
	if fork.Meta().SessionCache.Requests != 0 || fork.Meta().RoundCache.Requests != 0 || fork.Meta().SuggestionCache.Requests != 0 || fork.Meta().SuggestionUsage.TotalTokens != 0 {
		t.Fatal("fork inherited consumption")
	}
}

func TestCacheUnknownAndExplicitMiss(t *testing.T) {
	var cache CacheUsage
	cache.add(model.Usage{InputTokens: 100, CacheReadReported: true})
	if rate, ok := cache.Efficiency(); !ok || rate != 0 {
		t.Fatal("reported zero is a cache miss", rate, ok)
	}
	cache.add(model.Usage{InputTokens: 100})
	if _, ok := cache.Efficiency(); ok {
		t.Fatal("missing cache statistics reported as zero")
	}
	legacy := Meta{TotalUsage: model.Usage{InputTokens: 100, TotalTokens: 100}, UsageCursor: 1}
	collectUsage(&legacy, []core.Event{usageEvent(2, "run_legacy", model.Usage{InputTokens: 1, CacheReadTokens: 99, TotalTokens: 100, CacheReadReported: true})})
	if _, ok := legacy.SessionCache.Efficiency(); ok {
		t.Fatal("legacy unrecorded history presented as complete")
	}
	gap := Meta{UsageCursor: 1}
	collectUsage(&gap, []core.Event{usageEvent(5, "run_gap", model.Usage{InputTokens: 10, CacheReadTokens: 90, TotalTokens: 100, CacheReadReported: true})})
	if _, ok := gap.RoundCache.Efficiency(); ok {
		t.Fatal("retention gap hidden in round usage")
	}
	if _, ok := gap.SessionCache.Efficiency(); ok {
		t.Fatal("retention gap hidden in session usage")
	}
	truncated := Meta{}
	collectUsage(&truncated, []core.Event{{Sequence: 1, Kind: "step.completed", Truncated: true}})
	if !truncated.SessionCache.Incomplete || !truncated.RoundCache.Incomplete {
		t.Fatal("truncated usage hidden")
	}
}
