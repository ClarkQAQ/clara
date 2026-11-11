package db

import "testing"

func TestConversationActivityMigrationReadsHistoricalReplies(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	seedResidentModesV9(t, ctx, root)

	conn, err := openPool(root, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	_, seedErr := conn.ExecContext(ctx, `
INSERT INTO turns(id,conversation_id,state,started_at,plan_mode)
  VALUES ('ordinary-completed','ordinary','completed',1,0);
INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at,channel_id)
  VALUES ('previous-reply','ordinary','ordinary-completed','assistant','old reply',1,''),
         ('copied-reply','ordinary','','assistant','copied history',1,''),
         ('previous-web-reply','running','running-mixed','assistant','old Clara web reply',1,'web'),
         ('previous-external-reply','running','running-mixed','assistant','old external reply',1,'external');
`)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if seedErr != nil {
		t.Fatal(seedErr)
	}

	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	database := store.For(Conversations)
	for chat, reply := range map[string]string{"ordinary": "previous-reply", "running": "previous-web-reply"} {
		var lock, readSequence, replySequence int64
		err := database.QueryRowContext(ctx, `SELECT c.locked,c.read_sequence,m.sequence FROM conversations c
			JOIN messages m ON m.conversation_id=c.id WHERE c.id=? AND m.id=?`, chat, reply).Scan(&lock, &readSequence, &replySequence)
		if err != nil || lock != 0 || readSequence == 0 || readSequence != replySequence {
			t.Fatalf("%s: lock=%d read=%d reply=%d error=%v", chat, lock, readSequence, replySequence, err)
		}
	}
}
