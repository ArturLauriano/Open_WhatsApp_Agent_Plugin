package main

import (
	"context"
	pb "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAttachmentScope(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "allow.json")
	if err := os.WriteFile(in, []byte("{\"11@s.whatsapp.net\":\"allowed\",\"12@g.us\":\"other\"}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALLOWLIST", in)
	db, err := openMessages(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	chat := "11@s.whatsapp.net"
	for _, tt := range []struct {
		id              string
		once, ephemeral bool
		size            uint64
		allowed         bool
	}{{"regular", false, false, 100, true}, {"once", true, false, 100, false}, {"temporary", false, true, 100, false}, {"oversize", false, false, maxAttachment + 1, false}} {
		m := &events.Message{IsViewOnce: tt.once, IsEphemeral: tt.ephemeral, Message: &pb.Message{ImageMessage: &pb.ImageMessage{DirectPath: proto.String("/attachment?p=1"), MediaKey: make([]byte, 32), FileSHA256: make([]byte, 32), FileEncSHA256: make([]byte, 32), FileLength: proto.Uint64(tt.size)}}}
		m.Info.ID = tt.id
		m.Info.Timestamp = time.Now()
		if e := save(db, m, chat, "allowed"); e != nil {
			t.Fatal(e)
		}
		if _, e := attachmentFor(ctx, db, chat, tt.id); (e == nil) != tt.allowed {
			t.Fatalf("%s: %v", tt.id, e)
		}
	}
	for _, q := range [][2]string{{"12@g.us", "regular"}, {"13@s.whatsapp.net", "regular"}, {chat, "invalid/name"}, {chat, "missing"}} {
		if _, e := attachmentFor(ctx, db, q[0], q[1]); e == nil {
			t.Fatal("accepted wrong attachment reference")
		}
	}
	if _, e := db.Exec("DELETE FROM attachment_access WHERE chat_jid=? AND id=?", chat, "regular"); e != nil {
		t.Fatal(e)
	}
	if _, e := attachmentFor(ctx, db, chat, "regular"); e == nil {
		t.Fatal("accepted legacy attachment without eligibility")
	}
	if _, e := db.Exec("INSERT INTO attachment_access (chat_jid,id) VALUES (?,?)", chat, "regular"); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec("DELETE FROM messages WHERE chat_jid=? AND id=?", chat, "regular"); e != nil {
		t.Fatal(e)
	}
	if _, e := attachmentFor(ctx, db, chat, "regular"); e == nil {
		t.Fatal("accepted removed attachment")
	}
}
func TestAttachmentExtension(t *testing.T) {
	for _, tt := range []struct{ kind, data, ext string }{{"document", "%PDF-1.4", ".pdf"}, {"image", "\xff\xd8\xff", ".jpg"}, {"image", "not an image", ""}, {"document", "<html>", ".bin"}} {
		ext, _, e := mediaExtension(tt.kind, []byte(tt.data))
		if ext != tt.ext || (e != nil) != (tt.ext == "") {
			t.Fatalf("bad suffix for %q: %s %v", tt.data, ext, e)
		}
	}
}
