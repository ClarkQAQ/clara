CREATE TABLE model_channels (
  id TEXT PRIMARY KEY,
  config TEXT NOT NULL,
  credentials BLOB
);
CREATE TABLE managed_models (
  id TEXT PRIMARY KEY,
  config TEXT NOT NULL,
  active INTEGER NOT NULL DEFAULT 0,
  revision INTEGER NOT NULL DEFAULT 1,
  price_version INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE model_prices (
  version INTEGER PRIMARY KEY AUTOINCREMENT,
  model_id TEXT NOT NULL,
  price TEXT NOT NULL
);
