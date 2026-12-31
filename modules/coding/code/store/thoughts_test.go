package code

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
)

func TestThoughtStreamsKeepDistinctBlocksAndDiscardAttempt(t *testing.T) {
	at := time.Now()
	turn := Turn{ID: "run_test"}
	emit := func(kind, id, delta string, summary ...string) {
		t.Helper()
		body, err := json.Marshal(model.StreamPart{ID: id, Delta: delta, ProviderMetadata: model.ProviderMetadata{
			ReasoningSummary: summary, EncryptedReasoning: new("opaque"),
		}})
		if err != nil {
			t.Fatal(err)
		}
		turn.collect([]core.Event{{RunID: turn.ID, Sequence: turn.Cursor + 1, Kind: kind, At: at, Data: body}})
	}
	emit("reasoning_start", "one", "")
	emit("reasoning_delta", "one", "first ")
	emit("reasoning_start", "two", "")
	emit("reasoning_delta", "two", "duplicate", "summary")
	emit("reasoning_delta", "one", "block")
	emit("reasoning_delta", "two", "ignored", "summary updated")
	if got := turn.Thoughts.Pending(time.Time{}); len(got) != 2 || got[0].Text != "first block" || got[1].Text != "summary updated" {
		t.Fatalf("pending thoughts: %+v", got)
	}
	at = at.Add(250 * time.Millisecond)
	emit("reasoning_end", "one", "ignored")
	emit("reasoning_end", "one", "ignored")
	emit("reasoning_end", "two", "", "summary updated", "another paragraph")
	emit("reasoning_end", "three", "", "second summary")
	emit("reasoning_start", "hidden", "")
	emit("reasoning_end", "hidden", "")
	if len(turn.Cells) != 3 || turn.Cells[0].Text != "first block" || !turn.Cells[0].ThoughtLocal ||
		turn.Cells[0].ThoughtAt.Sub(turn.Cells[0].ThoughtStarted) != 250*time.Millisecond ||
		turn.Cells[1].Text != "summary updated\nanother paragraph" || turn.Cells[1].ThoughtLocal ||
		turn.Cells[2].Text != "second summary" || !turn.Cells[2].ThoughtLocal {
		t.Fatalf("stored thoughts: %+v", turn.Cells)
	}
	emit("reasoning_start", "retry", "discard")
	emit("model.stream_reset", "", "")
	if len(turn.Cells) != 0 || turn.Bytes != 0 || len(turn.Thoughts) != 0 {
		t.Fatalf("attempt survived reset: %+v", turn)
	}
	emit("reasoning_delta", "one", "partial")
	emit("run.cancelled", "", "")
	if len(turn.Cells) != 2 || turn.Cells[0].Text != "partial" || len(turn.Thoughts) != 0 {
		t.Fatalf("interrupted stream lost: %+v", turn)
	}
}

func TestThoughtRecoveryAcrossCheckpointsAndReplayGap(t *testing.T) {
	home := t.TempDir()
	store := New(home, Meta{Project: "/project"})
	defer store.Close()
	state := core.State{ID: "session_thoughts", ActiveRun: "run_thoughts", Messages: []model.Message{model.NewUserMessage("task")}}
	saveArchiveState(t, store, &state)
	observe := func(kind model.StreamPartType, delta string) core.Event {
		t.Helper()
		part := model.StreamPart{Type: kind, ID: "r", Delta: delta}
		store.ObserveReply(part)
		data, err := json.Marshal(part)
		if err != nil {
			t.Fatal(err)
		}
		return core.Event{Kind: string(kind), RunID: state.ActiveRun, At: time.Now(), Data: data}
	}
	start := observe(model.StreamPartTypeReasoningStart, "")
	start.Sequence = 1
	first := observe(model.StreamPartTypeReasoningDelta, "first")
	first.Sequence = 2
	state.Events = []core.Event{start, first}
	saveArchiveState(t, store, &state)
	snapshot := store.ActiveTurn()
	snapshot.Thoughts[0].Text[0] = 'X'
	if got := store.ActiveTurn().Thoughts.Pending(time.Time{}); len(got) != 1 || got[0].Text != "first" {
		t.Fatalf("active thoughts not isolated: %+v", got)
	}
	middle := strings.Repeat("段落", 5000)
	observe(model.StreamPartTypeReasoningDelta, middle)
	last := observe(model.StreamPartTypeReasoningDelta, "last")
	last.Sequence = 5000
	end := observe(model.StreamPartTypeReasoningEnd, "")
	end.Sequence = 5001
	state.Events = []core.Event{last, end}
	saveArchiveState(t, store, &state)
	state.ActiveRun = ""
	state.Events = append(state.Events, core.Event{Sequence: 5002, Kind: "run.completed"})
	saveArchiveState(t, store, &state)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(home, state.ID, "/project")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	turn, err := reopened.ReadTurn(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(turn.Cells) != 1 || turn.Cells[0].ThoughtRef == "" || !turn.Cells[0].ThoughtLocal ||
		turn.Cells[0].ThoughtText(home) != "first"+middle+"last" || len(turn.Thoughts) != 0 {
		t.Fatal("checkpoint lost or duplicated a visible reasoning block")
	}
}
