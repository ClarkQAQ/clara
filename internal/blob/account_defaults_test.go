package blob

import (
	"bytes"
	"crypto/sha512"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"clara/internal/db/ent"
)

func TestWriteAccountWithDefaultsRollsBackFailedSecondUpload(t *testing.T) {
	chatKey := fmt.Sprintf("/fixture/prefix/%x", sha512.Sum512(defaultChatInstructions))
	agentKey := fmt.Sprintf("/fixture/prefix/%x", sha512.Sum512(defaultAgentInstructions))
	fixture := &s3TransferFixture{objects: make(map[string]s3TransferObject)}
	var rejectAgent, chatUploaded atomic.Bool
	rejectAgent.Store(true)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == agentKey && rejectAgent.Load() {
			_, found := fixture.get(chatKey)
			chatUploaded.Store(found)
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
			return
		}
		fixture.serve(w, r)
	}))
	t.Cleanup(backend.Close)

	ctx := t.Context()
	cfg := s3TestConfig(backend.URL)
	cfg.DataRoot = t.TempDir()
	database := openBlobTestDB(t, cfg.DataRoot)
	store, err := New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	const account = "new-account"
	create := func(tx *ent.Tx) (string, error) {
		return account, tx.Account.Create().SetID(account).SetEmail("new-account@example.test").
			SetPasswordHash("").SetCreatedAt(0).Exec(ctx)
	}
	if err := store.WriteAccountWithDefaults(ctx, create); err == nil || !chatUploaded.Load() {
		t.Fatalf("second upload did not fail after the first succeeded: %v", err)
	}
	if _, err := database.Account.Get(ctx, account); !ent.IsNotFound(err) {
		t.Fatalf("account survived rollback: %v", err)
	}
	if exists, err := database.File.Query().Exist(ctx); exists || err != nil {
		t.Fatalf("instruction metadata survived rollback: %t, %v", exists, err)
	}
	if exists, err := database.Blob.Query().Exist(ctx); exists || err != nil {
		t.Fatalf("blob metadata survived rollback: %t, %v", exists, err)
	}
	if _, exists := fixture.get(chatKey); exists {
		t.Fatal("first uploaded object survived rollback")
	}

	rejectAgent.Store(false)
	if err := store.WriteAccountWithDefaults(ctx, create); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		scope Scope
		path  string
		body  []byte
	}{
		{Instructions, InstructionsPath, defaultChatInstructions},
		{ResidentInstructions, InstructionsPath, defaultAgentInstructions},
		{HomeGreetings, HomeGreetingsPath, defaultHomeGreetings},
	} {
		body, revision, err := store.Scope(test.scope).ReadVersion(ctx, account, test.path)
		if err != nil || revision != fmt.Sprintf("%x", sha512.Sum512(test.body)) || !bytes.Equal(body, test.body) {
			t.Fatalf("%s after retry: size %d, revision %q, error %v", test.scope, len(body), revision, err)
		}
	}
}
