package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const recentHistoryWindow = 7 * 24 * time.Hour
const backfillLimit = 50

func collectConfiguredMessages(mode string, configured bool) bool {
	return mode != "pair-code-setup" && (mode != "directory" || configured)
}

// The gap table is local, not an export. Keep only a digest of the message ID,
// its authorized chat, and the message timestamp. Never log these records.
const gapSchema = `CREATE TABLE IF NOT EXISTS dot_decrypt_gaps (
	chat_jid TEXT NOT NULL,
	message_key BLOB NOT NULL,
	stamp INTEGER NOT NULL,
	PRIMARY KEY(chat_jid,message_key)
);`

func recordDecryptGap(db *sql.DB, chat string, info types.MessageInfo, now time.Time) error {
	if chat == "" || info.ID == "" ||
		(!info.Timestamp.IsZero() && info.Timestamp.Before(now.Add(-recentHistoryWindow))) {
		return nil
	}
	stamp := info.Timestamp
	if stamp.IsZero() || stamp.After(now) {
		stamp = now
	}
	key := sha256.Sum256([]byte(info.ID))
	// A duplicate failure received *after* a successful delivery is not a gap.
	_, err := db.Exec(`INSERT INTO dot_decrypt_gaps(chat_jid,message_key,stamp)
		SELECT ?,?,? WHERE NOT EXISTS (
			SELECT 1 FROM messages WHERE chat_jid=? AND id=?
		) AND NOT EXISTS (
			SELECT 1 FROM dot_revisions WHERE chat_jid=? AND id=? AND revoked=1
		) ON CONFLICT DO NOTHING`, chat, key[:], stamp.Unix(),
		chat, info.ID, chat, info.ID)
	return err
}

type gapExecutor interface {
	Exec(string, ...any) (sql.Result, error)
}

func resolveDecryptGap(db gapExecutor, chat string, id types.MessageID) error {
	key := sha256.Sum256([]byte(id))
	_, err := db.Exec("DELETE FROM dot_decrypt_gaps WHERE chat_jid=? AND message_key=?", chat, key[:])
	return err
}

func unresolvedDecryptions(db *sql.DB, allowed map[string]string, now time.Time) (int, error) {
	// Remove expired or revoked metadata without retaining historical IDs.
	keys := make([]string, 0, len(allowed))
	for chat := range allowed {
		keys = append(keys, chat)
	}
	chats, err := json.Marshal(keys)
	if err != nil {
		return 0, err
	}
	_, err = db.Exec(`DELETE FROM dot_decrypt_gaps WHERE stamp < ?
		OR chat_jid NOT IN (SELECT value FROM json_each(?))`, now.Add(-recentHistoryWindow).Unix(), chats)
	if err != nil {
		return 0, err
	}
	var count int
	err = db.QueryRow("SELECT count(*) FROM dot_decrypt_gaps").Scan(&count)
	return count, err
}

func recentAnchor(db *sql.DB, chat string, now time.Time) (*types.MessageInfo, error) {
	if !jidPattern.MatchString(chat) {
		return nil, errors.New("invalid history chat")
	}
	jid, err := types.ParseJID(chat)
	if err != nil {
		return nil, err
	}
	info := &types.MessageInfo{MessageSource: types.MessageSource{Chat: jid}}
	var stamp time.Time
	// Anchor the *oldest* existing recent record: the intended operation is
	// to retrieve history immediately preceding it, not to send a broad request.
	err = db.QueryRow(`SELECT id,timestamp,is_from_me FROM messages
		WHERE chat_jid=? AND id<>'' AND julianday(timestamp)>=julianday(?)
		AND julianday(timestamp)<=julianday(?) ORDER BY julianday(timestamp),id LIMIT 1`,
		chat, now.Add(-recentHistoryWindow).UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339)).
		Scan(&info.ID, &stamp, &info.IsFromMe)
	if err != nil {
		return nil, err
	}
	info.Timestamp = stamp
	return info, nil
}

// The backfill state belongs to a single bridge run. Only aggregate diagnostics
// are returned by /health; neither chat nor request/anchor identifiers escape.
type syncDiagnostics struct {
	mu               sync.Mutex
	target           string
	requestID        types.MessageID
	anchorTime       time.Time
	anchorID         types.MessageID
	backfillStatus   string
	received         map[types.MessageID]struct{}
	unconfirmed      bool
	confirmedChunk   bool
	processingErrors int
}

func newSyncDiagnostics(target string) *syncDiagnostics {
	s := &syncDiagnostics{target: target, received: make(map[types.MessageID]struct{})}
	if target == "" {
		s.backfillStatus = "not_requested"
	} else {
		s.backfillStatus = "pending"
	}
	return s
}

type backfillDiagnostics struct {
	Status          string `json:"status"`
	ReceivedRecords int    `json:"received_records"`
}

func (s *syncDiagnostics) snapshot() (backfillDiagnostics, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return backfillDiagnostics{Status: s.backfillStatus, ReceivedRecords: len(s.received)}, s.processingErrors
}

func (s *syncDiagnostics) processingFailed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.processingErrors++
}

func (s *syncDiagnostics) begin(id types.MessageID, anchor *types.MessageInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requestID, s.anchorTime, s.anchorID, s.backfillStatus = id, anchor.Timestamp, anchor.ID, "waiting"
}

func (s *syncDiagnostics) finish(status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A correlated response can arrive while the network acknowledgment is
	// still pending; don't replace successful evidence with a transport error.
	if s.backfillStatus == "response_received" || s.backfillStatus == "empty_response" {
		return
	}
	if status == "no_response" {
		if s.confirmedChunk {
			status = "partial_response"
		} else if s.unconfirmed {
			status = "unconfirmed_response"
		}
	}
	s.backfillStatus = status
}

// Account only for successfully parsed and persisted recent records. A delayed
// ON_DEMAND response from another chat or request must not complete this run.
// Without correlation metadata the evidence may be useful, but not confirmed.
// An explicit response must not import extra conversations on the user's
// behalf, even if the primary device unexpectedly includes them. Separately
// identified, already-authorized delivery from a previous run is ordinary sync.
func (s *syncDiagnostics) permitsHistoryConversation(evt *events.HistorySync, chat string) bool {
	if s.target == "" || evt.Data.GetSyncType() != waHistorySync.HistorySync_ON_DEMAND {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.requestID == "" {
		return true
	}
	session := evt.Notification.GetPeerDataRequestSessionID()
	return (session != "" && session != string(s.requestID)) || chat == s.target
}

func (s *syncDiagnostics) observesChat(evt *events.HistorySync, chat string) bool {
	return s.target != "" && chat == s.target && evt.Data.GetSyncType() == waHistorySync.HistorySync_ON_DEMAND
}

func (s *syncDiagnostics) storedRecord(db *sql.DB, chat string, msg types.MessageInfo) (bool, error) {
	var found bool
	err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM messages WHERE chat_jid=? AND id=?)", chat, msg.ID).Scan(&found)
	return found, err
}

func (s *syncDiagnostics) observeHistory(evt *events.HistorySync, chat string, records []types.MessageInfo) {
	noHistory := chat == "" && evt.Notification != nil && evt.Notification.GetSyncType() == waE2E.HistorySyncType_NO_HISTORY
	if !(s.observesChat(evt, chat) || noHistory) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.requestID == "" {
		return
	}
	switch s.backfillStatus {
	case "waiting", "response_received", "empty_response", "no_response",
		"partial_response", "unconfirmed_response", "request_failed":
		// A response can arrive shortly after the request timeout while
		// the bridge is still draining. Accept correlated late evidence.
	default:
		return
	}
	session := evt.Notification.GetPeerDataRequestSessionID()
	if session == "" {
		s.unconfirmed = true
		return
	}
	if session != string(s.requestID) {
		return
	}
	s.confirmedChunk = true
	if noHistory {
		if len(s.received) == 0 {
			s.backfillStatus = "empty_response"
		}
		return
	}
	for _, msg := range records {
		if msg.ID != "" && msg.ID != s.anchorID && !msg.Timestamp.After(s.anchorTime) && len(s.received) < backfillLimit {
			s.received[msg.ID] = struct{}{}
		}
	}
	// A response may arrive in multiple chunks. An explicit progress
	// indicator below 100 must not complete the run, even if the index
	// has temporarily settled. Older chunks cannot regress a terminal response.
	if (evt.Data.Progress != nil && evt.Data.GetProgress() < 100) ||
		(evt.Notification != nil && evt.Notification.Progress != nil && evt.Notification.GetProgress() < 100) {
		switch s.backfillStatus {
		case "empty_response":
			s.backfillStatus = "waiting"
		case "no_response", "unconfirmed_response", "request_failed":
			s.backfillStatus = "partial_response"
		}
		return
	}
	if len(s.received) != 0 {
		s.backfillStatus = "response_received"
	} else {
		s.backfillStatus = "empty_response"
	}
}

func (s *syncDiagnostics) requestHistory(ctx context.Context, client *whatsmeow.Client, db *sql.DB, offlineReady func() bool) {
	if s.target == "" {
		return
	}
	wait := time.NewTicker(500 * time.Millisecond)
	defer wait.Stop()
	for !offlineReady() || !client.IsConnected() || !client.IsLoggedIn() {
		select {
		case <-ctx.Done():
			s.finish("no_response")
			return
		case <-wait.C:
		}
	}
	// Re-read authorization immediately before requesting from the primary
	// device. Never choose a chat based on a model-created or supplied anchor.
	allowed, err := policy()
	if err != nil || allowed[s.target] == "" {
		s.finish("unavailable")
		return
	}
	anchor, err := recentAnchor(db, s.target, time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		s.finish("no_anchor")
		return
	}
	if err != nil {
		s.finish("unavailable")
		return
	}
	// The count is bounded even though the upstream protocol has no lower
	// timestamp bound. The event handler independently restricts storage to
	// the recent seven-day window and the current owner allowlist.
	own := client.Store.GetJID().ToNonAD()
	if own.IsEmpty() {
		s.finish("unavailable")
		return
	}
	// Authorization can change while waiting for the anchor/connection.
	if allowed, err = policy(); err != nil || allowed[s.target] == "" {
		s.finish("unavailable")
		return
	}
	request := client.BuildHistorySyncRequest(anchor, backfillLimit)
	id := client.GenerateMessageID()
	s.begin(id, anchor)
	// Same peer-operation pathway as SendPeerMessage, with a predetermined
	// stanza ID to correlate even a very fast notification.
	sendCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	_, err = client.SendMessage(sendCtx, own, request, whatsmeow.SendRequestExtra{
		Peer: true, ID: id, Timeout: 20 * time.Second,
	})
	cancel()
	if err != nil {
		s.finish("request_failed")
		return
	}
	timer := time.NewTimer(60 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		s.finish("no_response")
	case <-timer.C:
		s.finish("no_response")
	}
}
