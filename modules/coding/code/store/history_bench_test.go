package code

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
)

// BenchmarkHistoryArchive exercises the same turn pattern before and after archival.
func BenchmarkHistoryArchive(b *testing.B) {
	for i := 0; i < b.N; i++ {
		home := b.TempDir()
		store := New(home, Meta{Project: "/project"})
		state := core.State{ID: "session_archive"}
		text := strings.Repeat("验收", 50000)
		for j := range 10 {
			state.ActiveRun = fmt.Sprintf("run_%d", j)
			state.Messages = []model.Message{model.NewUserMessage(text + state.ActiveRun)}
			save := func() {
				state.Revision++
				if err := store.Save(b.Context(), state); err != nil {
					b.Fatal(err)
				}
			}
			save()
			state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: state.ActiveRun + text}}}}
			save()
			state.Messages = append(state.Messages, state.Staged...)
			state.Staged = nil
			state.ActiveRun = ""
			save()
		}
		if err := store.Close(); err != nil {
			b.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(home, databaseName))
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(info.Size()), "db-bytes")
		start := b.Elapsed()
		reopened, err := Open(home, state.ID, "/project")
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64((b.Elapsed() - start).Microseconds()), "reopen-us")
		if err := reopened.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
