CREATE TABLE request_logs (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  account_id TEXT NOT NULL,
  alias TEXT NOT NULL,
  protocol TEXT NOT NULL,
  state TEXT NOT NULL,
  status INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0,
  attempts TEXT NOT NULL DEFAULT '[]',
  usage TEXT,
  tokens INTEGER,
  price_version INTEGER NOT NULL DEFAULT 0,
  price TEXT
);
CREATE INDEX requests_finished_time ON request_logs(created_at, sequence) WHERE finished_at>0;
CREATE INDEX requests_running ON request_logs(sequence) WHERE finished_at=0;
CREATE TABLE request_changes (
  cursor INTEGER PRIMARY KEY AUTOINCREMENT,
  request_sequence INTEGER NOT NULL
);
CREATE TABLE request_settings (
  singleton INTEGER PRIMARY KEY CHECK (singleton=1),
  days INTEGER NOT NULL DEFAULT 30,
  max_entries INTEGER NOT NULL DEFAULT 100000,
  cursor_floor INTEGER NOT NULL DEFAULT 0,
  completed_count INTEGER NOT NULL DEFAULT 0
);
INSERT INTO request_settings(singleton) VALUES(1);

CREATE TRIGGER request_finished AFTER UPDATE OF finished_at ON request_logs
WHEN OLD.finished_at=0 AND NEW.finished_at>0 BEGIN
  UPDATE request_settings SET completed_count=completed_count+1;
END;
CREATE TRIGGER request_removed AFTER DELETE ON request_logs
WHEN OLD.finished_at>0 BEGIN
  UPDATE request_settings SET completed_count=completed_count-1;
END;
