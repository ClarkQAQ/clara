package agenttest

import (
	"testing"

	"clara/ent/cloud/requestlog"
	"clara/internal/selected/agent/cloud"
)

func AssertModelCallLogs(t *testing.T, s *agent.Service, requestsPerCall ...int) {
	t.Helper()
	rows := s.DB.RequestLog.Query().Where(requestlog.KindEQ("model")).Order(requestlog.ByID()).AllX(t.Context())
	for i, n := range requestsPerCall {
		if len(rows) < n {
			t.Fatalf("model call %d: got %d requests, want %d", i, len(rows), n)
		}
		var first, failed int64
		for j, row := range rows[:n] {
			if row.RetryStartedAt != first || row.PriorFailedMs != failed {
				t.Fatalf("model call %d request %d: first start %d, failed ms %d, want %d and %d", i, j, row.RetryStartedAt, row.PriorFailedMs, first, failed)
			}
			if j+1 < n {
				first = rows[0].CreatedAt
				failed += min(row.FinishedAt, rows[j+1].CreatedAt) - row.CreatedAt
			}
		}
		rows = rows[n:]
	}
	if len(rows) != 0 {
		t.Fatalf("got %d extra model requests", len(rows))
	}
}
