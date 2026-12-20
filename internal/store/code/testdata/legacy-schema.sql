CREATE TABLE goose_db_version (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    version_id INTEGER NOT NULL,
    is_applied INTEGER NOT NULL,
    tstamp TIMESTAMP DEFAULT (datetime('now'))
);

INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1), (1, 1);

CREATE TABLE sessions (
    id TEXT NOT NULL PRIMARY KEY,
    project TEXT NOT NULL,
    cwd TEXT NOT NULL,
    updated_key TEXT NOT NULL,
    metadata BLOB NOT NULL,
    checkpoint BLOB NOT NULL
);

CREATE INDEX sessions_updated ON sessions (updated_key DESC, id);
CREATE INDEX sessions_project_updated ON sessions (project, updated_key DESC, id);
CREATE INDEX sessions_cwd_updated ON sessions (cwd, updated_key DESC, id);

CREATE TABLE turns (
    id TEXT NOT NULL PRIMARY KEY,
    before_messages BLOB NOT NULL,
    transcript BLOB
);

CREATE TABLE session_turns (
    session_id TEXT NOT NULL REFERENCES sessions (id),
    position INTEGER NOT NULL CHECK (position >= 0),
    turn_id TEXT NOT NULL REFERENCES turns (id),
    PRIMARY KEY (session_id, position),
    UNIQUE (session_id, turn_id)
);
