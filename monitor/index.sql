CREATE TABLE IF NOT EXISTS docs (
 row INTEGER PRIMARY KEY, chat TEXT NOT NULL, id TEXT NOT NULL, sender TEXT,
 timestamp TEXT NOT NULL, from_me INTEGER NOT NULL, media TEXT, text TEXT,
 transcript TEXT, language TEXT, model TEXT, UNIQUE(chat,id)
);
CREATE INDEX IF NOT EXISTS chronology ON docs(chat,timestamp,id);
CREATE VIRTUAL TABLE IF NOT EXISTS search USING fts5(text,transcript,tokenize='unicode61 remove_diacritics 2');
CREATE TABLE IF NOT EXISTS jobs (
 doc INTEGER PRIMARY KEY REFERENCES docs(row) ON DELETE CASCADE,
 status TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0,
 available REAL NOT NULL DEFAULT 0, lease TEXT, error TEXT
);
CREATE INDEX IF NOT EXISTS ready ON jobs(status,available);
CREATE TABLE IF NOT EXISTS audio_requests (
 doc INTEGER PRIMARY KEY REFERENCES jobs(doc) ON DELETE CASCADE,
 requested_at REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS cursors(chat TEXT PRIMARY KEY, seq INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS index_errors(chat TEXT NOT NULL,id TEXT NOT NULL,
 reason TEXT NOT NULL,PRIMARY KEY(chat,id));
CREATE TABLE IF NOT EXISTS health(key TEXT PRIMARY KEY, value TEXT);
INSERT OR IGNORE INTO health VALUES('installation',lower(hex(randomblob(16))));
CREATE TABLE IF NOT EXISTS outbox(seq INTEGER PRIMARY KEY AUTOINCREMENT,
 chat TEXT NOT NULL,id TEXT NOT NULL,name TEXT NOT NULL, at TEXT NOT NULL DEFAULT(strftime('%Y-%m-%dT%H:%M:%fZ','now')));
CREATE INDEX IF NOT EXISTS outbox_chat ON outbox(chat,seq);
CREATE TRIGGER IF NOT EXISTS doc_insert AFTER INSERT ON docs BEGIN
 INSERT INTO search(rowid,text,transcript) VALUES(new.row,new.text,new.transcript);
 INSERT INTO outbox(chat,id,name) VALUES(new.chat,new.id,'message.created');
END;
CREATE TRIGGER IF NOT EXISTS doc_update AFTER UPDATE ON docs BEGIN
 DELETE FROM search WHERE rowid=old.row;
 INSERT INTO search(rowid,text,transcript) VALUES(new.row,new.text,new.transcript);
 INSERT INTO outbox(chat,id,name) VALUES(new.chat,new.id,CASE WHEN new.transcript IS NOT old.transcript
 THEN 'transcript.updated' ELSE 'message.updated' END);
END;
CREATE TRIGGER IF NOT EXISTS doc_delete AFTER DELETE ON docs BEGIN
 DELETE FROM search WHERE rowid=old.row;
 INSERT INTO outbox(chat,id,name) VALUES(old.chat,old.id,'message.deleted');
END;
CREATE TABLE IF NOT EXISTS exports(destination TEXT PRIMARY KEY, seq INTEGER NOT NULL);
