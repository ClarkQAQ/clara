package agenttest

import (
	"encoding/json"
	"testing"

	"clara/ent/cloud/submission"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
)

func ForEachBranchDatabase(t *testing.T, check func(*testing.T, *agent.Service)) {
	t.Helper()
	t.Run("SQLite", func(t *testing.T) { check(t, New(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		database, err := store.Initialize(t.Context(), store.Config{DataRoot: cfg.DataRoot, DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		check(t, TestServiceWithDatabase(t, database, cfg))
	})
}

func SubmittedFilePath(t *testing.T, s *agent.Service, key string, index int) string {
	t.Helper()
	row, err := s.DB.Submission.Query().Where(submission.KeyEQ(key)).Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var files []chatlog.MessageAttachment
	if err = json.Unmarshal(row.Attachments, &files); err != nil || index >= len(files) {
		t.Fatalf("attachments = %s, %v", row.Attachments, err)
	}
	return files[index].Path
}
