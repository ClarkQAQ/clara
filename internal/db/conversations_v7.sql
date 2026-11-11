CREATE TABLE resident_agents (
  id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
  account_id TEXT NOT NULL UNIQUE REFERENCES account_owners(id) ON DELETE CASCADE,
  paused INTEGER NOT NULL DEFAULT 0
);
INSERT INTO resident_agents SELECT id,account_id,paused FROM conversations WHERE kind='clara';
CREATE TRIGGER resident_identity AFTER INSERT ON conversations WHEN NEW.kind='clara'
BEGIN
  INSERT INTO resident_agents(id,account_id,paused) VALUES(NEW.id,NEW.account_id,NEW.paused);
END;
CREATE TRIGGER resident_pause AFTER UPDATE OF paused ON conversations WHEN NEW.kind='clara'
BEGIN
  UPDATE resident_agents SET paused=NEW.paused WHERE id=NEW.id;
END;
CREATE TABLE resident_runs (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES resident_agents(id) ON DELETE CASCADE,
  state TEXT NOT NULL CHECK(state IN ('queued','running','completed','failed','stopped','interrupted')),
  error TEXT NOT NULL DEFAULT '',
  acknowledged INTEGER NOT NULL DEFAULT 0,
  started_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0,
  checkpoint BLOB,
  model_alias TEXT NOT NULL DEFAULT '',
  reasoning_effort TEXT NOT NULL DEFAULT '',
  plan_mode INTEGER CHECK(plan_mode IN (0,1))
);
CREATE UNIQUE INDEX resident_active_run ON resident_runs(conversation_id) WHERE state IN ('queued','running');
INSERT INTO resident_runs(rowid,id,conversation_id,state,error,acknowledged,started_at,finished_at,checkpoint,model_alias,reasoning_effort,plan_mode) SELECT rowid,* FROM turns WHERE conversation_id IN (SELECT id FROM resident_agents);
ALTER TABLE turn_inputs RENAME TO old_turn_inputs;
CREATE TABLE turn_inputs (
  turn_id TEXT NOT NULL,
  message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  delivered INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(turn_id,message_id)
);
INSERT INTO turn_inputs SELECT * FROM old_turn_inputs;
DROP TABLE old_turn_inputs;
ALTER TABLE channel_outbox RENAME TO old_channel_outbox;
CREATE TABLE channel_outbox (
  id TEXT PRIMARY KEY,
  turn_id TEXT NOT NULL,
  message_id TEXT NOT NULL DEFAULT '',
  binding_id TEXT NOT NULL,
  credential BLOB NOT NULL,
  body TEXT NOT NULL,
  reply_key TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'pending',
  files TEXT NOT NULL DEFAULT '[]',
  progress INTEGER NOT NULL DEFAULT 0
);
INSERT INTO channel_outbox SELECT o.turn_id,o.turn_id,coalesce(m.id,''),o.binding_id,c.credential,o.body,o.reply_key,o.state,o.files,o.progress
FROM old_channel_outbox o JOIN channel_bindings c ON c.id=o.binding_id LEFT JOIN messages m ON m.id=o.turn_id||':answer';
DROP TABLE old_channel_outbox;
DELETE FROM turns WHERE conversation_id IN (SELECT id FROM resident_agents);
CREATE VIEW runs AS
SELECT CAST(rowid AS INTEGER) AS rowid,* FROM turns
UNION ALL SELECT CAST(rowid AS INTEGER) AS rowid,* FROM resident_runs;
CREATE TRIGGER runs_insert INSTEAD OF INSERT ON runs BEGIN
INSERT INTO turns(id,conversation_id,state,error,acknowledged,started_at,finished_at,checkpoint,model_alias,reasoning_effort,plan_mode) SELECT NEW.id,NEW.conversation_id,NEW.state,coalesce(NEW.error,''),coalesce(NEW.acknowledged,0),NEW.started_at,coalesce(NEW.finished_at,0),NEW.checkpoint,coalesce(NEW.model_alias,''),coalesce(NEW.reasoning_effort,''),NEW.plan_mode WHERE NEW.conversation_id NOT IN (SELECT id FROM resident_agents);
INSERT INTO resident_runs(id,conversation_id,state,error,acknowledged,started_at,finished_at,checkpoint,model_alias,reasoning_effort,plan_mode) SELECT NEW.id,NEW.conversation_id,NEW.state,coalesce(NEW.error,''),coalesce(NEW.acknowledged,0),NEW.started_at,coalesce(NEW.finished_at,0),NEW.checkpoint,coalesce(NEW.model_alias,''),coalesce(NEW.reasoning_effort,''),NEW.plan_mode WHERE NEW.conversation_id IN (SELECT id FROM resident_agents);
END;
CREATE TRIGGER runs_update INSTEAD OF UPDATE ON runs BEGIN
UPDATE turns SET state=NEW.state,error=NEW.error,acknowledged=NEW.acknowledged,started_at=NEW.started_at,finished_at=NEW.finished_at,checkpoint=NEW.checkpoint,model_alias=NEW.model_alias,reasoning_effort=NEW.reasoning_effort,plan_mode=NEW.plan_mode WHERE id=OLD.id;
UPDATE resident_runs SET state=NEW.state,error=NEW.error,acknowledged=NEW.acknowledged,started_at=NEW.started_at,finished_at=NEW.finished_at,checkpoint=NEW.checkpoint,model_alias=NEW.model_alias,reasoning_effort=NEW.reasoning_effort,plan_mode=NEW.plan_mode WHERE id=OLD.id;
END;
CREATE TRIGGER turns_cleanup AFTER DELETE ON turns BEGIN DELETE FROM turn_inputs WHERE turn_id=OLD.id; DELETE FROM channel_outbox WHERE turn_id=OLD.id; END;
CREATE TRIGGER resident_runs_cleanup AFTER DELETE ON resident_runs BEGIN DELETE FROM turn_inputs WHERE turn_id=OLD.id; DELETE FROM channel_outbox WHERE turn_id=OLD.id; END;
CREATE TABLE agent_contexts (
  owner_id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
  version INTEGER NOT NULL DEFAULT 0,
  history BLOB NOT NULL DEFAULT '[]'
);
INSERT INTO agent_contexts(owner_id,history)
SELECT c.id,coalesce((SELECT json_extract(CAST(r.checkpoint AS TEXT),'$.History') FROM runs r
 WHERE r.conversation_id=c.id AND r.rowid>c.context_floor AND r.checkpoint IS NOT NULL
 ORDER BY r.started_at DESC,r.rowid DESC LIMIT 1),c.seed,'[]') FROM conversations c;
UPDATE resident_runs SET checkpoint=NULL WHERE state='completed';
CREATE TRIGGER context_identity AFTER INSERT ON conversations BEGIN
 INSERT INTO agent_contexts(owner_id,history) VALUES(NEW.id,coalesce(NEW.seed,'[]'));
END;
UPDATE messages SET channel_id='unknown',channel_label='历史渠道未知' WHERE conversation_id IN (SELECT id FROM resident_agents);
UPDATE messages SET channel_id=(SELECT ci.binding_id FROM channel_inputs ci WHERE ci.message_id=messages.id),
 channel_label=(SELECT c.platform||' · '||c.peer FROM channel_inputs ci JOIN channel_bindings c ON c.id=ci.binding_id WHERE ci.message_id=messages.id)
WHERE EXISTS(SELECT 1 FROM channel_inputs ci JOIN channel_bindings c ON c.id=ci.binding_id WHERE ci.message_id=messages.id);
UPDATE messages SET channel_id=(SELECT binding_id FROM channel_outbox o WHERE o.message_id=messages.id),
 channel_label=(SELECT c.platform||' · '||c.peer FROM channel_outbox o JOIN channel_bindings c ON c.id=o.binding_id WHERE o.message_id=messages.id),
 delivery_state=(SELECT state FROM channel_outbox o WHERE o.message_id=messages.id)
WHERE EXISTS(SELECT 1 FROM channel_outbox o WHERE o.message_id=messages.id);
CREATE INDEX message_channel ON messages(conversation_id,channel_id,sequence);
CREATE INDEX outbox_pending ON channel_outbox(binding_id,state);
CREATE TABLE resident_events (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  agent_id TEXT NOT NULL REFERENCES resident_agents(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  message_id TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  delivered INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX resident_inbox ON resident_events(agent_id,delivered,sequence);
INSERT INTO resident_events(id,agent_id,run_id,kind,message_id,body,delivered,created_at)
SELECT m.id,m.conversation_id,i.turn_id,m.role,CASE WHEN m.role IN ('automation','goal') THEN '' ELSE m.id END,
CASE WHEN m.role IN ('automation','goal') THEN m.body ELSE '' END,i.delivered,m.created_at
FROM turn_inputs i JOIN messages m ON m.id=i.message_id JOIN resident_agents a ON a.id=m.conversation_id;
INSERT OR IGNORE INTO resident_events(id,agent_id,run_id,kind,body,created_at)
 SELECT p.id,p.conversation_id,p.turn_id,p.role,p.body,p.created_at FROM submissions p JOIN resident_agents a ON a.id=p.conversation_id
 WHERE p.role IN ('automation','goal') AND p.status='queued';
INSERT OR IGNORE INTO resident_events(id,agent_id,run_id,kind,body,delivered,created_at)
 SELECT m.id,m.conversation_id,m.turn_id,m.role,m.body,1,m.created_at FROM messages m JOIN resident_agents a ON a.id=m.conversation_id
 WHERE m.role IN ('automation','goal');
DELETE FROM submissions WHERE role IN ('automation','goal') AND conversation_id IN (SELECT id FROM resident_agents);
DELETE FROM messages WHERE role IN ('automation','goal') AND conversation_id IN (SELECT id FROM resident_agents);
CREATE TRIGGER resident_input AFTER INSERT ON turn_inputs
WHEN EXISTS(SELECT 1 FROM messages m JOIN resident_agents a ON a.id=m.conversation_id WHERE m.id=NEW.message_id)
BEGIN
 INSERT INTO resident_events(id,agent_id,run_id,kind,message_id,delivered,created_at)
 SELECT m.id,m.conversation_id,NEW.turn_id,m.role,m.id,NEW.delivered,m.created_at FROM messages m WHERE m.id=NEW.message_id
 ON CONFLICT(id) DO UPDATE SET run_id=excluded.run_id,delivered=excluded.delivered;
END;
CREATE TRIGGER resident_input_delivered AFTER UPDATE OF delivered ON turn_inputs BEGIN
 UPDATE resident_events SET delivered=NEW.delivered WHERE message_id=NEW.message_id AND run_id=NEW.turn_id;
END;
CREATE TRIGGER delivery_changed AFTER UPDATE OF delivery_state ON messages WHEN OLD.delivery_state<>NEW.delivery_state
BEGIN
 INSERT INTO events(conversation_id,turn_id,kind,body,created_at) VALUES(NEW.conversation_id,NEW.turn_id,'message',NEW.id,CAST(unixepoch('subsec')*1000 AS INTEGER));
END;
INSERT OR IGNORE INTO resident_events(id,agent_id,run_id,kind,message_id,body,created_at)
 SELECT p.id,p.conversation_id,p.turn_id,p.role,p.id,p.body,p.created_at FROM submissions p JOIN resident_agents a ON a.id=p.conversation_id WHERE p.status='queued';
CREATE TRIGGER resident_submission AFTER INSERT ON submissions WHEN EXISTS(SELECT 1 FROM resident_agents WHERE id=NEW.conversation_id)
BEGIN
 INSERT OR IGNORE INTO resident_events(id,agent_id,run_id,kind,message_id,body,created_at) VALUES(NEW.id,NEW.conversation_id,NEW.turn_id,NEW.role,NEW.id,NEW.body,NEW.created_at);
END;
CREATE TRIGGER resident_submission_removed AFTER UPDATE OF status ON submissions WHEN NEW.status='removed'
BEGIN
 UPDATE resident_events SET delivered=1,run_id='' WHERE id=NEW.id AND delivered=0;
END;
