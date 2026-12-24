package main

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	pb "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestHistoryAndLiveDedup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.db")
	db, e := openMessages(path)
	if e != nil {
		t.Fatal(e)
	}
	msg := &events.Message{Message: &pb.Message{Conversation: proto.String("hello")}}
	msg.Info.ID = "1"
	msg.Info.Timestamp = time.Now()
	msg.Info.IsFromMe = true
	for _, j := range []string{"11@s.whatsapp.net", "12@g.us", "11@s.whatsapp.net"} {
		if err := save(db, msg, j, "test"); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	db, e = openMessages(path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, query := range []string{"SELECT count(*) FROM messages WHERE is_from_me", "SELECT count(*) FROM dot_changes"} {
		var n int
		if e = db.QueryRow(query).Scan(&n); e != nil || n != 2 {
			t.Fatal(n, e)
		}
	}
}

func TestPrivateBridge(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "allow.json")
	os.WriteFile(file, []byte("{}"), 0600)
	t.Setenv("ALLOWLIST", file)
	ctx := context.Background()
	container, e := sqlstore.New(ctx, "sqlite", filepath.Join(dir, "session.db")+"?_pragma=foreign_keys(1)", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer container.Close()
	device, e := container.GetFirstDevice(ctx)
	if e != nil {
		t.Fatal(e)
	}
	client := whatsmeow.NewClient(device, nil)
	var db *sql.DB
	api := workerAPI(client, db, "secret", &atomic.Bool{}, newSyncDiagnostics(""))
	for _, tcase := range []struct {
		path, body, token string
		status            int
	}{
		{"/audio", `{"chat":"11@g.us","id":"1"}`, "secret", 404}, {"/send", "", "secret", 404}, {"/audio", "", "", 401},
	} {
		req := httptest.NewRequest("POST", tcase.path, strings.NewReader(tcase.body))
		req.Header.Set("Authorization", "Bearer "+tcase.token)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != tcase.status {
			t.Fatal(w.Code)
		}
	}
}

func TestRevisionBeforeHistoryAndRevocation(t *testing.T) {
	db, err := openMessages(filepath.Join(t.TempDir(), "messages.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	jid := "11@s.whatsapp.net"
	msg := &events.Message{Message: &pb.Message{Conversation: proto.String("original")}}
	msg.Info.ID = "original-id"
	msg.Info.Timestamp = time.Now()
	revision := &pb.ProtocolMessage{Type: pb.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String(msg.Info.ID)},
		EditedMessage: &pb.Message{Conversation: proto.String("updated")}}
	change := &events.Message{Message: &pb.Message{ProtocolMessage: revision}}
	if err = save(db, change, jid, "test"); err != nil {
		t.Fatal(err)
	}
	if err = save(db, msg, jid, "test"); err != nil {
		t.Fatal(err)
	}
	var body string
	if err = db.QueryRow("SELECT content FROM messages").Scan(&body); err != nil || body != "updated" {
		t.Fatal(body, err)
	}
	revision.Type = pb.ProtocolMessage_REVOKE.Enum()
	revision.EditedMessage = nil
	if err = save(db, change, jid, "test"); err != nil {
		t.Fatal(err)
	}
	if err = save(db, msg, jid, "test"); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT content FROM messages").Scan(&body); err != sql.ErrNoRows {
		t.Fatal(err)
	}
}
