package main

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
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
	anchor, err := recentAnchor(db, chat, "", now)
	if err != nil || anchor.ID != "later" || anchor.Chat.String() != chat ||
		!anchor.IsFromMe || !anchor.Timestamp.Equal(now.Add(-time.Hour)) {
		t.Fatalf("wrong anchor or timestamp: %v", err)
	}
	if selected, err := recentAnchor(db, chat, "recent", now); err != nil || selected.ID != "recent" || !selected.Timestamp.Equal(now.Add(-2*time.Hour)) {
		t.Fatal("explicit stored anchor was not selected")
	}
	for _, id := range []string{"old", "future", "other", "missing"} {
		if _, err := recentAnchor(db, chat, id, now); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("invalid/unavailable anchor accepted", id)
		}
	}
	if _, err := recentAnchor(db, "999@g.us", "", now); !errors.Is(err, sql.ErrNoRows) {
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
	if status, _ := s2.snapshot(); status.Status != "unconfirmed_response" || status.ReceivedRecords != 0 || status.ObservedRecords != 1 {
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

func TestVerifiedAliasScopeAndExistingMessageDedup(t *testing.T) {
	pn, lid, unrelated := "12001@s.whatsapp.net", "23001@lid", "12002@s.whatsapp.net"
	allowed := map[string]string{pn: "Same name", lid: "Same name", unrelated: "Same name"}
	lookup := func(_ context.Context, j types.JID) (types.JID, error) {
		switch j.String() {
		case pn:
			return types.ParseJID(lid)
		case lid:
			return types.ParseJID(pn)
		}
		return types.EmptyJID, nil
	}
	if got := historyScope(context.Background(), lid, pn, allowed, lookup); got != pn {
		t.Fatal("verified alias response lost")
	}
	if got := historyScope(context.Background(), unrelated, pn, allowed, lookup); got != unrelated {
		t.Fatal("matched display name merged")
	}
	if got := historyScope(context.Background(), lid, pn, map[string]string{lid: "same"}, lookup); got != lid {
		t.Fatal("revoked target matched")
	}
	db, err := openMessages(filepath.Join(t.TempDir(), "synthetic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	msg := makeSyntheticMessage("synthetic-record", time.Now())
	if err := save(db, msg, pn, allowed[pn]); err != nil {
		t.Fatal(err)
	}
	if got, err := preferExistingAlias(context.Background(), db, lid, msg.Info.ID, allowed, lookup); err != nil || got != pn {
		t.Fatal("verified echo not deduplicated", err)
	}
	if got, err := preferExistingAlias(context.Background(), db, unrelated, msg.Info.ID, allowed, lookup); err != nil || got != unrelated {
		t.Fatal("unrelated same ID incorrectly deduplicated", err)
	}
	if got, err := preferExistingAlias(context.Background(), db, lid, msg.Info.ID, map[string]string{lid: "Same name"}, lookup); err != nil || got != lid {
		t.Fatal("revoked alternate disclosed", err)
	}
}

func TestAcceptedSendArchiveOnlyAuthorizedAndIdempotent(t *testing.T) {
	pn, lid := "12001@s.whatsapp.net", "23001@lid"
	route := []string{pn, lid}
	db, err := openMessages(filepath.Join(t.TempDir(), "synthetic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	msg := makeSyntheticMessage("synthetic", time.Now()).Message
	own, _ := types.ParseJID("29001@lid")
	receipt := outboundReceipt{Status: "attempt_reserved_delivery_unknown", MessageID: "test-message", Timestamp: time.Now()}
	allowed := map[string]string{lid: "Authorized"}
	persist := func(a map[string]string) {
		if err := persistAcceptedOutbound(db, route, own, msg, receipt, a); err != nil {
			t.Fatal(err)
		}
	}
	persist(allowed)
	receipt.Status = "accepted_by_whatsapp"
	persist(map[string]string{"1234@g.us": "Other"})
	persist(allowed)
	persist(map[string]string{pn: "Authorized", lid: "Authorized"})
	var count int
	if err := db.QueryRow("SELECT count(*) FROM messages WHERE id=? AND chat_jid=? AND is_from_me=1", receipt.MessageID, lid).Scan(&count); err != nil || count != 1 {
		t.Fatal("expected exact authorized accepted outbound once", count, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM messages").Scan(&count); err != nil || count != 1 {
		t.Fatal("duplicate or unauthorized archive", count, err)
	}
}

func TestExplicitHistoryOwnerInput(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	valid := `{"chat":"123@g.us","id":"synthetic_anchor","timestamp":"2030-01-10T11:30:00Z","from_me":false,"count":50}`
	allowed := map[string]string{"123@g.us": "Synthetic"}
	parsed, err := parseExplicitHistory(strings.NewReader(valid), allowed, now)
	if err != nil || parsed.anchor().ID != "synthetic_anchor" || parsed.anchor().IsFromMe || parsed.Count != 50 {
		t.Fatalf("valid owner anchor rejected: %v", err)
	}
	for _, bad := range []string{
		strings.Replace(valid, "123@g.us", "456@g.us", 1),
		strings.Replace(valid, `"count":50`, `"count":51`, 1),
		strings.Replace(valid, `"count":50`, `"count":0`, 1),
		strings.Replace(valid, `"from_me":false,`, "", 1),
		strings.Replace(valid, "2030-01-10", "2030-01-01", 1),
		strings.Replace(valid, "2030-01-10", "2030-01-11", 1),
		valid + "{}",
	} {
		if _, err := parseExplicitHistory(strings.NewReader(bad), allowed, now); err == nil {
			t.Fatal("invalid owner anchor accepted")
		}
	}
}
