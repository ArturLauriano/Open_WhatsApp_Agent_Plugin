package main

import (
	"bytes"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"time"

	pb "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

//go:embed journal.sql
var journal string

var jidPattern = regexp.MustCompile(`^[0-9]+(-[0-9]+)?@(s\.whatsapp\.net|lid|g\.us)$`)

func policy() (map[string]string, error) {
	data, err := os.ReadFile(setting("ALLOWLIST", "/config/allowlist.json"))
	if err != nil {
		return nil, err
	}
	var chats map[string]string
	if json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), &chats) != nil || chats == nil {
		return nil, errors.New("invalid allowlist")
	}
	for jid, alias := range chats {
		if !jidPattern.MatchString(jid) || alias == "" {
			return nil, errors.New("invalid allowlist entry")
		}
	}
	return chats, nil
}

func openMessages(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	tx, err := db.Begin()
	if err == nil {
		defer tx.Rollback()
		_, err = tx.Exec(schema + journal + gapSchema)
		if err == nil {
			err = tx.Commit()
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type media interface {
	GetURL() string
	GetDirectPath() string
	GetMediaKey() []byte
	GetFileSHA256() []byte
	GetFileEncSHA256() []byte
	GetFileLength() uint64
}

func extract(m *pb.Message) (body, kind, filename string, attachment media) {
	body = m.GetConversation()
	if body == "" {
		body = m.GetExtendedTextMessage().GetText()
	}
	switch {
	case m.GetAudioMessage() != nil:
		a := m.GetAudioMessage()
		return body, "audio", "audio.ogg", a
	case m.GetImageMessage() != nil:
		a := m.GetImageMessage()
		return a.GetCaption(), "image", "image.jpg", a
	case m.GetVideoMessage() != nil:
		a := m.GetVideoMessage()
		return a.GetCaption(), "video", "video.mp4", a
	case m.GetDocumentMessage() != nil:
		a := m.GetDocumentMessage()
		return a.GetCaption(), "document", a.GetFileName(), a
	case m.GetStickerMessage() != nil:
		return body, "sticker", "sticker.webp", m.GetStickerMessage()
	case m.GetContactMessage() != nil:
		return m.GetContactMessage().GetDisplayName(), "contact", "", nil
	case m.GetContactsArrayMessage() != nil:
		return m.GetContactsArrayMessage().GetDisplayName(), "contacts", "", nil
	case m.GetLocationMessage() != nil:
		return m.GetLocationMessage().GetName(), "location", "", nil
	case m.GetLiveLocationMessage() != nil:
		return m.GetLiveLocationMessage().GetCaption(), "live_location", "", nil
	case m.GetReactionMessage() != nil:
		return m.GetReactionMessage().GetText(), "reaction", "", nil
	}
	for _, poll := range []*pb.PollCreationMessage{m.GetPollCreationMessage(), m.GetPollCreationMessageV2(), m.GetPollCreationMessageV3(), m.GetPollCreationMessageV5(), m.GetPollCreationMessageV6()} {
		if poll != nil {
			return poll.GetName(), "poll", "", nil
		}
	}
	return body, "", "", nil
}

func save(db *sql.DB, evt *events.Message, jid, alias string) error {
	if p := evt.Message.GetProtocolMessage(); p != nil {
		return applyRevision(db, evt, jid, p)
	}
	body, kind, name, a := extract(evt.Message)
	if evt.Info.ID == "" || evt.Info.Timestamp.IsZero() || (body == "" && kind == "") {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stamp := evt.Info.Timestamp.UTC().Format("2006-01-02 15:04:05+00:00")
	_, err = tx.Exec(`INSERT INTO chats VALUES(?,?,?) ON CONFLICT(jid) DO UPDATE SET name=excluded.name,
 last_message_time=CASE WHEN julianday(excluded.last_message_time)>coalesce(julianday(last_message_time),0)
 THEN excluded.last_message_time ELSE last_message_time END`, jid, alias, stamp)
	if err != nil {
		return err
	}
	var link string
	var key, hash, enc []byte
	var length uint64
	if a != nil && !((kind == "image" || kind == "document") && (evt.IsViewOnce || evt.IsEphemeral)) {
		link = a.GetURL()
		if link == "" {
			link = a.GetDirectPath()
		}
		key = a.GetMediaKey()
		hash = a.GetFileSHA256()
		enc = a.GetFileEncSHA256()
		length = a.GetFileLength()
	}
	_, err = tx.Exec(`INSERT INTO messages(id,chat_jid,sender,content,timestamp,is_from_me,media_type,filename,url,media_key,file_sha256,file_enc_sha256,file_length)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id,chat_jid) DO NOTHING`, evt.Info.ID, jid, evt.Info.Sender.ToNonAD().String(), body, stamp, evt.Info.IsFromMe, kind, name, link, key, hash, enc, length)
	if err != nil {
		return err
	}
	if kind == "image" || kind == "document" {
		if !evt.IsViewOnce && !evt.IsEphemeral && a != nil && len(key) == 32 && len(hash) == 32 && len(enc) == 32 {
			_, err = tx.Exec("INSERT INTO attachment_access(chat_jid,id) SELECT chat_jid,id FROM messages WHERE chat_jid=? AND id=? AND file_sha256=? AND file_enc_sha256=? AND media_key=? AND media_type=? AND NOT EXISTS (SELECT 1 FROM dot_revisions WHERE chat_jid=? AND id=? AND revoked=1) ON CONFLICT DO NOTHING", jid, evt.Info.ID, hash, enc, key, kind, jid, evt.Info.ID)
		} else {
			_, err = tx.Exec("DELETE FROM attachment_access WHERE chat_jid=? AND id=?", jid, evt.Info.ID)
		}
		if err != nil {
			return err
		}
	}
	if err = resolveDecryptGap(tx, jid, evt.Info.ID); err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO dot_meta VALUES('last_sync',?)", time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Remember edits and revocations even when history delivers the original later.
func applyRevision(db *sql.DB, evt *events.Message, jid string, p *pb.ProtocolMessage) error {
	id := p.GetKey().GetID()
	if id == "" || p.Type == nil {
		return nil
	}
	revoked := p.GetType() == pb.ProtocolMessage_REVOKE
	if !revoked && (p.GetType() != pb.ProtocolMessage_MESSAGE_EDIT || p.GetEditedMessage() == nil) {
		return nil
	}
	body, _, _, _ := extract(p.GetEditedMessage())
	stamp := p.GetTimestampMS()
	if stamp == 0 {
		stamp = evt.Info.Timestamp.UnixMilli()
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO dot_revisions VALUES(?,?,?,?,?) ON CONFLICT(chat_jid,id) DO UPDATE SET
	edited_ms=excluded.edited_ms,revoked=excluded.revoked,content=excluded.content
	WHERE dot_revisions.revoked=0 AND (excluded.revoked=1 OR excluded.edited_ms>dot_revisions.edited_ms)`, jid, id, stamp, revoked, body)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	if revoked {
		_, err = tx.Exec("DELETE FROM messages WHERE chat_jid=? AND id=?", jid, id)
	} else {
		_, err = tx.Exec("UPDATE messages SET content=? WHERE chat_jid=? AND id=? AND content IS NOT ?", body, jid, id, body)
	}
	if err != nil {
		return err
	}
	if revoked {
		if err = resolveDecryptGap(tx, jid, id); err != nil {
			return err
		}
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO dot_meta VALUES('last_sync',?)", time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return err
	}
	return tx.Commit()
}
