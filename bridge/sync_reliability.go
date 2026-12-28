package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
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

func recentAnchor(db *sql.DB, chat, requestedID string, now time.Time) (*types.MessageInfo, error) {
	if !jidPattern.MatchString(chat) || (requestedID != "" && !attachmentIDPattern.MatchString(requestedID)) {
		return nil, errors.New("invalid history chat")
	}
	jid, err := types.ParseJID(chat)
	if err != nil {
		return nil, err
	}
	info := &types.MessageInfo{MessageSource: types.MessageSource{Chat: jid}}
	var stamp time.Time
	// Use the newest real record by default to cover gaps between the
	// records already observed. An optional exact locally stored older ID
	// allows a subsequent bounded request, without trusting a supplied stamp.
	err = db.QueryRow(`SELECT id,timestamp,is_from_me FROM messages
		WHERE chat_jid=? AND id<>'' AND julianday(timestamp)>=julianday(?)
		AND julianday(timestamp)<=julianday(?) AND (?='' OR id=?)
		ORDER BY julianday(timestamp) DESC,id DESC LIMIT 1`,
		chat, now.Add(-recentHistoryWindow).UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339),
		requestedID, requestedID).Scan(&info.ID, &stamp, &info.IsFromMe)
	if err != nil {
		return nil, err
	}
	info.Timestamp = stamp
	return info, nil
}

// The backfill state belongs to a single bridge run. Only aggregate diagnostics
// are returned by /health; neither chat nor request/anchor identifiers escape.
// Explicit anchor mode is owner-only. The caller supplies a real known message,
// never a fabricated ID, and the bridge checks scope/window and bounds before
// sending a peer request to the primary device.
type explicitHistoryRequest struct {
	Chat      string    `json:"chat"`
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	FromMe    *bool     `json:"from_me"`
	Count     int       `json:"count"`
}

func parseExplicitHistory(r io.Reader, allowed map[string]string, now time.Time) (explicitHistoryRequest, error) {
	var req explicitHistoryRequest
	raw, err := io.ReadAll(io.LimitReader(r, 4097))
	if err != nil || len(raw) > 4096 {
		return explicitHistoryRequest{}, errors.New("invalid history anchor input")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || !jidPattern.MatchString(req.Chat) || allowed[req.Chat] == "" || !attachmentIDPattern.MatchString(req.ID) || req.Timestamp.IsZero() || req.Timestamp.Before(now.Add(-recentHistoryWindow)) || req.Timestamp.After(now) || req.FromMe == nil || req.Count < 1 || req.Count > backfillLimit {
		return explicitHistoryRequest{}, errors.New("expected authorized chat, genuine recent anchor ID and timestamp, direction, and count 1-50")
	}
	return req, nil
}
func (r explicitHistoryRequest) anchor() *types.MessageInfo {
	jid, _ := types.ParseJID(r.Chat) // already validated at owner entry point
	return &types.MessageInfo{MessageSource: types.MessageSource{Chat: jid, IsFromMe: *r.FromMe}, ID: r.ID, Timestamp: r.Timestamp}
}

type syncDiagnostics struct {
	mu               sync.Mutex
	target           string
	explicit         *types.MessageInfo
	requestLimit     int
	requestID        types.MessageID
	anchorTime       time.Time
	anchorID         types.MessageID
	backfillStatus   string
	received         map[types.MessageID]struct{}
	observed         map[types.MessageID]struct{}
	unconfirmed      bool
	confirmedChunk   bool
	processingErrors int
}

func newSyncDiagnostics(target string) *syncDiagnostics {
	s := &syncDiagnostics{target: target, requestLimit: backfillLimit, received: make(map[types.MessageID]struct{}), observed: make(map[types.MessageID]struct{})}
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
	ObservedRecords int    `json:"observed_records"`
}

func (s *syncDiagnostics) snapshot() (backfillDiagnostics, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return backfillDiagnostics{Status: s.backfillStatus, ReceivedRecords: len(s.received), ObservedRecords: len(s.observed)}, s.processingErrors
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
	if session != "" && session != string(s.requestID) {
		return
	}
	for _, msg := range records {
		if msg.ID != "" && msg.ID != s.anchorID && !msg.Timestamp.After(s.anchorTime) {
			if session != "" && len(s.received) < s.requestLimit {
				s.received[msg.ID] = struct{}{}
			}
			if len(s.observed) < s.requestLimit {
				s.observed[msg.ID] = struct{}{}
			}
		}
	}
	// Ensure every confirmed record is also reflected in the observed count,
	// while keeping both counts bounded if uncorrelated data arrived earlier.
	for id := range s.received {
		if _, ok := s.observed[id]; !ok {
			if len(s.observed) >= s.requestLimit {
				for candidate := range s.observed {
					if _, confirmed := s.received[candidate]; !confirmed {
						delete(s.observed, candidate)
						break
					}
				}
			}
			s.observed[id] = struct{}{}
		}
	}
	if session == "" {
		s.unconfirmed = true
		return
	}
	s.confirmedChunk = true
	if noHistory {
		if len(s.received) == 0 {
			s.backfillStatus = "empty_response"
		}
		return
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

func (s *syncDiagnostics) requestHistory(ctx context.Context, client *whatsmeow.Client, db *sql.DB, requestedAnchor string, offlineReady func() bool) {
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
	anchor := s.explicit
	if anchor == nil {
		anchor, err = recentAnchor(db, s.target, requestedAnchor, time.Now())
	} else if anchor.Timestamp.Before(time.Now().Add(-recentHistoryWindow)) || anchor.Timestamp.After(time.Now()) {
		s.finish("no_anchor")
		return
	}
	// The other JID may contain the only observed anchor. Only a mapping
	// provided by the linked device and a current exact allowlist entry
	// permit considering it; no display-name inference.
	if errors.Is(err, sql.ErrNoRows) {
		target, parseErr := types.ParseJID(s.target)
		if parseErr == nil {
			alt, mapErr := client.Store.GetAltJID(ctx, target)
			if mapErr == nil && !alt.IsEmpty() && allowed[alt.ToNonAD().String()] != "" &&
				historyScope(ctx, target.String(), alt.ToNonAD().String(), allowed, client.Store.GetAltJID) == alt.ToNonAD().String() {
				anchor, err = recentAnchor(db, alt.ToNonAD().String(), requestedAnchor, time.Now())
			}
		}
	}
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
	if allowed, err = policy(); err != nil || allowed[s.target] == "" || allowed[anchor.Chat.String()] == "" {
		s.finish("unavailable")
		return
	}
	request := client.BuildHistorySyncRequest(anchor, s.requestLimit)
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

// historyScope maps a verified server-linked alias to an exact authorized target
// for diagnostics/scope filtering only. Persisted records keep their authorized
// observed JID. Names are never identity evidence.
func historyScope(ctx context.Context, observed, target string, allowed map[string]string, lookup func(context.Context, types.JID) (types.JID, error)) string {
	if target == "" || observed == target || allowed[observed] == "" || allowed[target] == "" {
		return observed
	}
	from, err := types.ParseJID(observed)
	if err != nil || (from.Server != types.HiddenUserServer && from.Server != types.DefaultUserServer) {
		return observed
	}
	mapped, err := lookup(ctx, from.ToNonAD())
	if err == nil && !mapped.IsEmpty() && mapped.Server != from.Server &&
		(mapped.Server == types.HiddenUserServer || mapped.Server == types.DefaultUserServer) &&
		mapped.ToNonAD().String() == target {
		return target
	}
	return observed
}

// preferExistingAlias avoids adding a second copy of the same message to an
// already-authorized, server-verified PN/LID pair. It does not migrate rows or
// deduplicate unrelated chats, even when names or message IDs match.
func preferExistingAlias(ctx context.Context, db *sql.DB, chat, id string, allowed map[string]string, lookup func(context.Context, types.JID) (types.JID, error)) (string, error) {
	jid, err := types.ParseJID(chat)
	if err != nil || id == "" || allowed[chat] == "" ||
		(jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer) {
		return chat, nil
	}
	alt, err := lookup(ctx, jid)
	if err != nil || alt.IsEmpty() || alt.Server == jid.Server ||
		(alt.Server != types.DefaultUserServer && alt.Server != types.HiddenUserServer) {
		return chat, nil
	}
	other := alt.ToNonAD().String()
	if allowed[other] == "" {
		return chat, nil
	}
	var result string
	err = db.QueryRow(`SELECT candidate FROM (
      SELECT ? AS candidate,0 AS priority WHERE EXISTS(SELECT 1 FROM messages WHERE chat_jid=? AND id=?) OR EXISTS(SELECT 1 FROM dot_revisions WHERE chat_jid=? AND id=?)
      UNION ALL
      SELECT ? AS candidate,1 AS priority WHERE EXISTS(SELECT 1 FROM messages WHERE chat_jid=? AND id=?) OR EXISTS(SELECT 1 FROM dot_revisions WHERE chat_jid=? AND id=?)
      ) ORDER BY priority LIMIT 1`, chat, chat, id, chat, id, other, other, id, other, id).Scan(&result)
	if errors.Is(err, sql.ErrNoRows) {
		return chat, nil
	}
	return result, err
}
