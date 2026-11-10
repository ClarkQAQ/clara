CREATE TABLE audit_entries (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  actor_id TEXT NOT NULL,
  identity_id TEXT NOT NULL,
  action TEXT NOT NULL,
  target_id TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  before_json TEXT,
  after_json TEXT,
  details_json TEXT
);
CREATE INDEX audit_time ON audit_entries(created_at DESC, sequence DESC);
CREATE TABLE audit_settings (
  singleton INTEGER PRIMARY KEY CHECK (singleton=1),
  days INTEGER NOT NULL DEFAULT 90
);
INSERT INTO audit_settings(singleton) VALUES(1);
