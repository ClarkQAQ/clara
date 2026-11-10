ALTER TABLE request_settings ADD COLUMN record_bodies INTEGER NOT NULL DEFAULT 1;
ALTER TABLE request_logs ADD COLUMN account_name TEXT NOT NULL DEFAULT '';
ALTER TABLE request_logs ADD COLUMN inbound_protocol TEXT NOT NULL DEFAULT '';
ALTER TABLE request_logs ADD COLUMN upstream TEXT;
ALTER TABLE request_logs ADD COLUMN tps REAL;
CREATE TABLE request_bodies (
  sequence INTEGER NOT NULL REFERENCES request_logs(sequence) ON DELETE CASCADE,
  direction TEXT NOT NULL CHECK(direction IN ('input','output')),
  state TEXT NOT NULL,
  format TEXT NOT NULL DEFAULT '',
  body BLOB,
  PRIMARY KEY(sequence,direction)
);
