package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"
)

type testExecQuerier func() error

func (q testExecQuerier) Exec(context.Context, string, any, any) error {
	return q()
}

func (q testExecQuerier) Query(context.Context, string, any, any) error {
	return q()
}

func TestDebugStatementsMeasureDriverDuration(t *testing.T) {
	for _, operation := range []string{"Exec", "Query"} {
		t.Run(operation, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const elapsed = 5 * time.Millisecond
				var output bytes.Buffer
				wantErr := errors.New("driver error")
				statements := debugStatements{
					ExecQuerier: testExecQuerier(func() error {
						time.Sleep(elapsed)
						if output.Len() != 0 {
							t.Error("statement was logged before the driver returned")
						}
						return wantErr
					}),
					logger: slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})),
					name:   "driver",
				}
				call := statements.Exec
				if operation == "Query" {
					call = statements.Query
				}
				if err := call(t.Context(), "SELECT 1", nil, nil); !errors.Is(err, wantErr) {
					t.Fatalf("returned error = %v, want %v", err, wantErr)
				}
				var record struct {
					Duration time.Duration `json:"duration"`
				}
				if err := json.Unmarshal(output.Bytes(), &record); err != nil {
					t.Fatal(err)
				}
				if record.Duration != elapsed {
					t.Errorf("logged duration = %s, want %s", record.Duration, elapsed)
				}
			})
		})
	}
}
