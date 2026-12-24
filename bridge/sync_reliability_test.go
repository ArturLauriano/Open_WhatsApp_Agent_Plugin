package main

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestDirectoryRespectsConfiguredCollection(t *testing.T) {
	if collectConfiguredMessages("directory", false) ||
		!collectConfiguredMessages("directory", true) ||
		collectConfiguredMessages("pair-code-setup", true) {
		t.Fatal("unexpected directory or pairing collection")
	}
}

func makeSyntheticMessage(id string, at time.Time) *events.Message {
	return &events.Message{
		Info:    types.MessageInfo{ID: id, Timestamp: at},
		Message: &waE2E.Message{Conversation: proto.String("synthetic")},
	}
}

func TestDecryptGapDedupRecoveryRetention(t *testing.T) {
	file := filepath.Join(t.TempDir(), "test.db")
	db, err := openMessages(file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC().Truncate(time.Second)
	one, two := "123@g.us", "456@g.us"
	gap := makeSyntheticMessage("gap", now.Add(-time.Minute))
	for i := 0; i < 2; i++ {
		if err := recordDecryptGap(db, one, gap.Info, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := recordDecryptGap(db, two, gap.Info, now); err != nil {
		t.Fatal(err)
	}
	if err := recordDecryptGap(db, one, makeSyntheticMessage("old", now.Add(-8*24*time.Hour)).Info, now); err != nil {
		t.Fatal(err)
	}
	if n, err := unresolvedDecryptions(db, map[string]string{one: "one"}, now); n != 1 || err != nil {
		t.Fatalf("expected one unique authorized gap; count=%d error=%v", n, err)
	}
	// Persistence across bridge restarts and removal of revoked chat metadata.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openMessages(file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n, err := unresolvedDecryptions(db, map[string]string{one: "one", two: "two"}, now); n != 1 || err != nil {
		t.Fatalf("expected durable gap and no revoked metadata; count=%d error=%v", n, err)
	}
	if err := save(db, gap, one, "one"); err != nil {
		t.Fatal(err)
	}
	// Successful storage atomically cleared the gap.
	if n, err := unresolvedDecryptions(db, map[string]string{one: "one"}, now); n != 0 || err != nil {
		t.Fatalf("save did not atomically clear gap: count=%d error=%v", n, err)
	}
	// Even a delayed duplicate undecryptable event must not recreate a gap.
	if err := recordDecryptGap(db, one, gap.Info, now); err != nil {
		t.Fatal(err)
	}
	if n, err := unresolvedDecryptions(db, map[string]string{one: "one"}, now); n != 0 || err != nil {
		t.Fatalf("resolved gap was recreated: count=%d error=%v", n, err)
	}
}

func TestRecentAnchorIsRealAndScoped(t *testing.T) {
	db, err := openMessages(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC().Truncate(time.Second)
	chat := "123@g.us"
	for _, item := range []struct {
		id, chat string
		at       time.Time
	}{
		{"old", chat, now.Add(-8 * 24 * time.Hour)},
		{"recent", chat, now.Add(-2 * time.Hour)},
		{"later", chat, now.Add(-time.Hour)},
		{"future", chat, now.Add(time.Hour)},
		{"other", "456@g.us", now.Add(-6 * 24 * time.Hour)},
	} {
		msg := makeSyntheticMessage(item.id, item.at)
		msg.Info.IsFromMe = true
		if err := save(db, msg, item.chat, "test"); err != nil {
			t.Fatal(err)
		}
	}
	anchor, err := recentAnchor(db, chat, now)
	if err != nil || anchor.ID != "recent" || anchor.Chat.String() != chat ||
		!anchor.IsFromMe || !anchor.Timestamp.Equal(now.Add(-2*time.Hour)) {
		t.Fatalf("wrong anchor or timestamp: %v", err)
	}
	if _, err := recentAnchor(db, "999@g.us", now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown conversation must not fabricate an anchor: %v", err)
	}
}

func syntheticHistory(session string) *events.HistorySync {
	return &events.HistorySync{
		Data:         &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_ON_DEMAND.Enum()},
		Notification: &waE2E.HistorySyncNotification{PeerDataRequestSessionID: proto.String(session)},
	}
}

func TestBackfillCorrelationDuplicatesAndLateChunks(t *testing.T) {
	chat := "123@g.us"
	now := time.Now()
	s := newSyncDiagnostics(chat)
	anchor := &types.MessageInfo{ID: "anchor", Timestamp: now}
	s.begin("request", anchor)
	records := []types.MessageInfo{
		{ID: "anchor", Timestamp: now},
		{ID: "A", Timestamp: now.Add(-time.Minute)},
		{ID: "A", Timestamp: now.Add(-time.Minute)},
		{ID: "future", Timestamp: now.Add(time.Minute)},
	}
	s.observeHistory(syntheticHistory("different"), chat, records)
	s.observeHistory(syntheticHistory("request"), "456@g.us", records)
	if status, _ := s.snapshot(); status.Status != "waiting" {
		t.Fatal("unrelated response completed an explicit request")
	}
	s.observeHistory(syntheticHistory("request"), chat, records[:1])
	if status, _ := s.snapshot(); status.Status != "empty_response" {
		t.Fatal("anchor alone is not returned history")
	}
	s.observeHistory(syntheticHistory("request"), chat, records)
	s.observeHistory(syntheticHistory("request"), chat, records)
	s.finish("no_response")
	if status, _ := s.snapshot(); status.Status != "response_received" || status.ReceivedRecords != 1 {
		t.Fatalf("duplicate and late response misclassified: %+v", status)
	}
	s2 := newSyncDiagnostics(chat)
	s2.begin("request", anchor)
	s2.observeHistory(syntheticHistory(""), chat, records)
	s2.finish("no_response")
	if status, _ := s2.snapshot(); status.Status != "unconfirmed_response" {
		t.Fatal("uncorrelated response should not claim completion")
	}
	s3 := newSyncDiagnostics(chat)
	s3.begin("request", anchor)
	s3.finish("no_response")
	if status, _ := s3.snapshot(); status.Status != "no_response" {
		t.Fatal("no response must be explicit")
	}
	s3.observeHistory(syntheticHistory("request"), chat, records)
	if status, _ := s3.snapshot(); status.Status != "response_received" || status.ReceivedRecords != 1 {
		t.Fatal("late correlated response must count while bridge still runs")
	}
}

func TestBackfillExplicitPartialChunk(t *testing.T) {
	chat := "123@g.us"
	now := time.Now()
	s := newSyncDiagnostics(chat)
	s.begin("request", &types.MessageInfo{ID: "anchor", Timestamp: now})
	first := syntheticHistory("request")
	first.Data.Progress = proto.Uint32(25)
	s.observeHistory(first, chat, []types.MessageInfo{{ID: "A", Timestamp: now.Add(-time.Minute)}})
	if status, _ := s.snapshot(); status.Status != "waiting" {
		t.Fatal("partial chunk completed the request")
	}
	s.finish("no_response")
	if status, _ := s.snapshot(); status.Status != "partial_response" || status.ReceivedRecords != 1 {
		t.Fatalf("partial chunk not diagnosed: %+v", status)
	}
}

func TestBackfillConversationScope(t *testing.T) {
	s := newSyncDiagnostics("123@g.us")
	s.begin("request", &types.MessageInfo{ID: "anchor", Timestamp: time.Now()})
	for _, response := range []*events.HistorySync{syntheticHistory("request"), syntheticHistory("")} {
		if s.permitsHistoryConversation(response, "456@g.us") ||
			!s.permitsHistoryConversation(response, "123@g.us") {
			t.Fatal("targeted response escaped its requested conversation")
		}
	}
	if !s.permitsHistoryConversation(syntheticHistory("previous"), "456@g.us") {
		t.Fatal("distinct earlier request's authorized delivery was discarded")
	}
}
