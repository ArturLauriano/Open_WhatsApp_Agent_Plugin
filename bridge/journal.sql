CREATE TABLE IF NOT EXISTS dot_changes (
    seq INTEGER PRIMARY KEY AUTOINCREMENT, chat_jid TEXT NOT NULL, id TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS dot_changes_chat ON dot_changes(chat_jid,seq);
CREATE TABLE IF NOT EXISTS dot_meta (key TEXT PRIMARY KEY, value TEXT);
CREATE TABLE IF NOT EXISTS dot_revisions (
 chat_jid TEXT NOT NULL, id TEXT NOT NULL, edited_ms INTEGER NOT NULL,
 revoked INTEGER NOT NULL, content TEXT, PRIMARY KEY(chat_jid,id)
);
CREATE TRIGGER IF NOT EXISTS dot_skip_revoked BEFORE INSERT ON messages
 WHEN EXISTS (SELECT 1 FROM dot_revisions WHERE chat_jid=new.chat_jid AND id=new.id AND revoked=1)
 BEGIN SELECT RAISE(IGNORE); END;
CREATE TRIGGER IF NOT EXISTS dot_restore_edit AFTER INSERT ON messages
 WHEN EXISTS (SELECT 1 FROM dot_revisions WHERE chat_jid=new.chat_jid AND id=new.id AND revoked=0)
 BEGIN UPDATE messages SET content=(SELECT content FROM dot_revisions
 WHERE chat_jid=new.chat_jid AND id=new.id) WHERE chat_jid=new.chat_jid AND id=new.id; END;
INSERT INTO dot_changes(chat_jid,id)
 SELECT chat_jid,id FROM messages WHERE chat_jid IS NOT NULL AND id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM dot_meta WHERE key='bootstrap');
INSERT OR IGNORE INTO dot_meta VALUES ('bootstrap','1');
CREATE TRIGGER IF NOT EXISTS dot_insert AFTER INSERT ON messages BEGIN
 INSERT INTO dot_changes(chat_jid,id) VALUES(new.chat_jid,new.id);
END;
CREATE TRIGGER IF NOT EXISTS dot_update AFTER UPDATE ON messages BEGIN
 INSERT INTO dot_changes(chat_jid,id) VALUES(new.chat_jid,new.id);
END;
CREATE TRIGGER IF NOT EXISTS dot_delete AFTER DELETE ON messages BEGIN
 INSERT INTO dot_changes(chat_jid,id) VALUES(old.chat_jid,old.id);
END;
