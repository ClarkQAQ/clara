package db

import (
	"context"
	"fmt"
	"testing"
)

func TestResidentModesUpgradePreservesInputsAndRecovery(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	seedResidentModesV9(t, ctx, root)

	for range 2 {
		store, err := Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		c := store.For(Conversations)
		checks := map[string]int{
			"PRAGMA user_version": 14,
			"SELECT count(*) FROM resident_retired_runs WHERE reason='goal'":                                                           2,
			"SELECT count(*) FROM resident_retired_runs WHERE run_id='plan-run' AND reason='plan'":                                     1,
			"SELECT count(*) FROM resident_runs WHERE id='queued-goal' AND state='stopped' AND finished_at>0":                          1,
			"SELECT count(*) FROM resident_runs WHERE id='queued-mixed' AND state='queued' AND plan_mode=0":                            1,
			"SELECT count(*) FROM resident_runs WHERE id='running-mixed' AND state='running' AND instr(checkpoint,'unknown-effect')>0": 1,
			"SELECT count(*) FROM resident_runs WHERE id='plan-run' AND state='queued' AND plan_mode=0":                                1,
			"SELECT count(*) FROM resident_events WHERE kind='goal' AND delivered=0":                                                   0,
			"SELECT count(*) FROM resident_events WHERE id IN ('goal-queued','goal-mixed') AND delivered=1 AND run_id=''":              2,
			"SELECT count(*) FROM resident_events WHERE id='goal-consumed' AND delivered=1 AND run_id='running-mixed'":                 1,
			"SELECT count(*) FROM resident_events WHERE id='user-input' AND delivered=0 AND run_id='queued-mixed'":                     1,
			"SELECT count(*) FROM resident_events WHERE id='automation-input' AND delivered=0 AND run_id='running-mixed'":              1,
			"SELECT count(*) FROM submissions WHERE id='pending-plan' AND status='queued' AND plan_mode=0 AND body='pending request'":  1,
			"SELECT count(*) FROM conversations WHERE id='plan' AND plan_mode=0 AND queue_paused=1 AND queue_version=1":                1,
			"SELECT count(*) FROM goals WHERE id='resident-goal' AND state='stopped' AND objective='old objective' AND turns_used=2":   1,
			"SELECT count(*) FROM goals WHERE id='ordinary-goal' AND state='active'":                                                   1,
			"SELECT count(*) FROM conversations WHERE id='ordinary' AND plan_mode=1 AND queue_paused=0":                                1,
			"SELECT count(*) FROM turns WHERE id='ordinary-run' AND state='queued' AND plan_mode=1":                                    1,
			"SELECT count(*) FROM messages WHERE id='outbound' AND body='already sent' AND delivery_state='delivered'":                 1,
			"SELECT count(*) FROM channel_outbox WHERE id='outbound' AND state='delivered'":                                            1,
		}
		for statement, want := range checks {
			var got int
			if err := c.QueryRowContext(ctx, statement).Scan(&got); err != nil || got != want {
				store.Close()
				t.Fatalf("%s: got %d want %d: %v", statement, got, want, err)
			}
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func seedResidentModesV9(t *testing.T, ctx context.Context, root string) {
	t.Helper()
	conn, err := openPool(root, Conversations)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	files := []string{"owners.sql", "conversations.sql"}
	for version := 2; version <= 9; version++ {
		files = append(files, fmt.Sprintf("conversations_v%d.sql", version))
	}
	for _, file := range files {
		schema, err := schemas.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, string(schema)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO account_owners VALUES ('a'), ('b'), ('c'), ('d');
INSERT INTO conversations(id,account_id,title,kind,updated_at,plan_mode)
  VALUES ('goal','a','Clara','clara',1,0), ('mixed','b','Clara','clara',1,0),
         ('running','c','Clara','clara',1,0), ('plan','d','Clara','clara',1,1),
         ('ordinary','a','Ordinary','ordinary',1,1);
INSERT INTO resident_runs(id,conversation_id,state,started_at,plan_mode,checkpoint)
  VALUES ('queued-goal','goal','queued',1,0,NULL), ('queued-mixed','mixed','queued',1,0,NULL),
         ('running-mixed','running','running',1,0,'{"Effects":{"unknown-effect":true}}'),
         ('plan-run','plan','queued',1,1,NULL);
INSERT INTO turns(id,conversation_id,state,started_at,plan_mode)
  VALUES ('ordinary-run','ordinary','queued',1,1);
INSERT INTO goals(id,conversation_id,objective,state,turn_budget,turns_used,token_budget)
  VALUES ('resident-goal','goal','old objective','active',3,2,0),
         ('ordinary-goal','ordinary','ordinary objective','active',3,0,0);
INSERT INTO resident_events(id,agent_id,run_id,kind,body,delivered,created_at)
  VALUES ('goal-queued','goal','queued-goal','goal','old goal',0,1),
         ('goal-mixed','mixed','queued-mixed','goal','old goal',0,1),
         ('goal-consumed','running','running-mixed','goal','old goal',1,1),
         ('automation-input','running','running-mixed','automation','pending automation',0,2);
INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at,delivery_state)
  VALUES ('user-input','mixed','queued-mixed','user','pending message',2,''),
         ('outbound','running','running-mixed','assistant','already sent',1,'delivered');
INSERT INTO turn_inputs(turn_id,message_id) VALUES ('queued-mixed','user-input');
INSERT INTO channel_outbox(id,turn_id,message_id,binding_id,credential,body,reply_key,state)
  VALUES ('outbound','running-mixed','outbound','binding',x'01','already sent','','delivered');
INSERT INTO submissions(id,conversation_id,role,body,mode,status,plan_mode,created_at)
  VALUES ('pending-plan','plan','user','pending request','queue','queued',1,2);
PRAGMA user_version=9;
`); err != nil {
		t.Fatal(err)
	}
}
