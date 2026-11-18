package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara-cloud/internal/config"
	"clara-cloud/internal/logging"
)

func TestAgentRunDiagnostics(t *testing.T) {
	for _, kind := range []string{"ordinary", "clara"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			resident := kind == "clara"
			s := testService(t)
			file := filepath.Join(t.TempDir(), "diagnostics.jsonl")
			logger, closeLogs, err := logging.New(config.Env{Debug: true, LogFile: file})
			if err != nil {
				t.Fatal(err)
			}
			defer closeLogs()
			s.Log = logger

			const title, message = "fixture private title", "fixture private message"
			const submissionID, requestID = "fixture-private-submission", "fixture-request-id"
			c, err := s.Create(ctx, "one", title, resident)
			if err != nil {
				t.Fatal(err)
			}
			request := logging.WithRequestID(ctx, requestID)
			if _, err := s.Submit(request, "one", c.ID, SubmitInput{Text: message, RequestID: submissionID}); err != nil {
				t.Fatal(err)
			}
			j := nextJob(t, s, c.ID)
			if resident {
				if _, err := s.begin(logging.WithRunID(ctx, j.turn), j); err != nil {
					t.Fatal(err)
				}
				if err := s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply); err != nil {
					t.Fatal(err)
				}
			} else if err := s.run(ctx, j); err != nil {
				t.Fatal(err)
			}

			closeLogs()
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			logs := string(raw)
			for _, expected := range []string{
				"agent submission accepted", "agent run started", "agent model step started", "agent model step finished", "agent run finished",
				`"status":"completed"`, `"level":"DEBUG"`, `"kind":"` + kind + `"`,
				`"conversation_id":"` + c.ID + `"`, `"request_id":"` + requestID + `"`,
			} {
				if !strings.Contains(logs, expected) {
					t.Errorf("missing diagnostic %q in %s", expected, logs)
				}
			}
			for line := range strings.SplitSeq(logs, "\n") {
				if line != "" && !strings.Contains(line, `"run_id":"`+j.turn+`"`) {
					t.Errorf("missing run correlation in %s", line)
				}
			}
			if resident && !strings.Contains(logs, `"resumed":true`) {
				t.Errorf("missing checkpoint resume in %s", logs)
			}
			for _, private := range []string{title, message, submissionID, "one@test.local"} {
				if strings.Contains(logs, private) {
					t.Errorf("application logs exposed fixture data %q", private)
				}
			}
		})
	}
}
