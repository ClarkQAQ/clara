CREATE TABLE index_documents (
  id INTEGER PRIMARY KEY,
  digest TEXT NOT NULL UNIQUE REFERENCES blobs(digest) ON DELETE CASCADE,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  tags TEXT NOT NULL,
  body TEXT NOT NULL
);

CREATE VIRTUAL TABLE index_documents_fts USING fts5(
  name, description, tags, body,
  content='index_documents', content_rowid='id', tokenize='trigram'
);

CREATE TRIGGER index_documents_insert AFTER INSERT ON index_documents BEGIN
  INSERT INTO index_documents_fts(rowid, name, description, tags, body)
  VALUES(new.id, new.name, new.description, new.tags, new.body);
END;

CREATE TRIGGER index_documents_delete AFTER DELETE ON index_documents BEGIN
  INSERT INTO index_documents_fts(index_documents_fts, rowid, name, description, tags, body)
  VALUES('delete', old.id, old.name, old.description, old.tags, old.body);
END;

CREATE TRIGGER index_file_delete AFTER DELETE ON special_files
WHEN old.kind = 'index' AND old.digest IS NOT NULL BEGIN
  DELETE FROM index_documents WHERE digest = old.digest AND NOT EXISTS (
    SELECT 1 FROM special_files WHERE kind = 'index' AND digest = old.digest
  );
END;

CREATE TRIGGER index_file_replace AFTER UPDATE OF digest ON special_files
WHEN old.kind = 'index' AND old.digest IS NOT NULL AND old.digest IS NOT new.digest BEGIN
  DELETE FROM index_documents WHERE digest = old.digest AND NOT EXISTS (
    SELECT 1 FROM special_files WHERE kind = 'index' AND digest = old.digest
  );
END;
