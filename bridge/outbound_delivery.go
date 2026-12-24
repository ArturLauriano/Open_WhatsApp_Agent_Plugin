package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Retain only approved, attempted payloads for a short retry window. The
// persistent approval marker remains one-use even after this cache expires.
const retryWindow = 24 * time.Hour
const retryLimit = 5
const retryRecordLimit = 1 << 20
const receiptWait = 8 * time.Second

type deliveryStatus struct {
	MessageID        string `json:"message_id"`
	DeliveryState    string `json:"delivery_state"`
	DeliveredCount   int    `json:"delivered_count"`
	ReadCount        int    `json:"read_count"`
	Group            bool   `json:"group"`
	ExpectedCount    int    `json:"expected_recipient_count"`
	RetryRequests    int    `json:"authorized_protocol_retry_requests"`
	OwnRetryRequests int    `json:"own_device_protocol_retry_requests"`
	RetryAvailable   bool   `json:"retry_payload_available"`
}

type retryRecord struct {
	ApprovalID string         `json:"approval_id"`
	MessageID  string         `json:"message_id"`
	Created    time.Time      `json:"created"`
	Chat       []string       `json:"chat"`
	Own        []string       `json:"own"`
	Recipients [][]string     `json:"recipients"`
	Payload    []byte         `json:"payload,omitempty"`
	States     map[int]string `json:"states,omitempty"`
	RetryCount int            `json:"retry_count"`
	OwnRetries int            `json:"own_retries"`
	Group      bool           `json:"group"`
}

type deliveryTracker struct {
	dir   string
	cache string
	aead  cipher.AEAD
	mu    sync.Mutex
	now   func() time.Time
}

func ownerDirectory(path string) error {
	f, err := openPrivateStaging(path)
	if err != nil {
		return errors.New("private outbound directory required")
	}
	return f.Close()
}

// Reuse the platform-specific private-file and no-reparse-point checks used by
// approved attachments. Neither message data nor key is printed or exported.
func readOwnerFile(dir, name string, limit int64) ([]byte, error) {
	if filepath.Base(name) != name {
		return nil, errors.New("invalid private filename")
	}
	folder, err := openPrivateStaging(dir)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	fi, err := folder.Stat()
	if err != nil {
		return nil, err
	}
	ri, err := root.Stat(".")
	if err != nil || !os.SameFile(fi, ri) {
		return nil, errors.New("private directory changed")
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !privateStagedMode(info) || info.Size() > limit {
		return nil, errors.New("invalid private file")
	}
	f, err := openPrivateStagedFile(root, dir, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !privateStagedMode(opened) {
		return nil, errors.New("private file changed")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errors.New("cannot read bounded private file")
	}
	return b, nil
}

func writeOwnerFile(dir, name string, data []byte) error {
	if filepath.Base(name) != name || ownerDirectory(dir) != nil {
		return errors.New("invalid private output")
	}
	f, err := os.CreateTemp(dir, ".delivery-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if _, err = readOwnerFile(dir, filepath.Base(f.Name()), retryRecordLimit); err != nil {
		return err
	}
	return replaceDeliveryFile(f.Name(), filepath.Join(dir, name))
}

func openDeliveryTracker(dir string, create bool) (*deliveryTracker, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("private send journal required")
	}
	cache := filepath.Join(dir, "retry-cache")
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		if err := ownerDirectory(dir); err != nil {
			return nil, err
		}
		if err := os.Mkdir(cache, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	if err := ownerDirectory(dir); err != nil {
		return nil, err
	}
	if err := ownerDirectory(cache); err != nil {
		return nil, err
	}
	key, err := readOwnerFile(cache, "retry.key", 32)
	if errors.Is(err, os.ErrNotExist) && create {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		// Exclusive creation protects against accidental key replacement.
		f, e := os.OpenFile(filepath.Join(cache, "retry.key"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, e
		}
		_, e = f.Write(key)
		if e == nil {
			e = f.Sync()
		}
		closeErr := f.Close()
		if e != nil {
			return nil, e
		}
		if closeErr != nil {
			return nil, closeErr
		}
		key, err = readOwnerFile(cache, "retry.key", 32)
	}
	if err != nil || len(key) != 32 {
		return nil, errors.New("private retry key unavailable")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &deliveryTracker{dir: dir, cache: cache, aead: aead, now: time.Now}, nil
}

func retryFilename(id string) string {
	digest := sha256.Sum256([]byte(id))
	return hex.EncodeToString(digest[:]) + ".enc"
}

func (t *deliveryTracker) readRecord(id string) (*retryRecord, error) {
	r, err := t.readRecordFile(retryFilename(id))
	if err != nil || r.MessageID != id {
		return nil, errors.New("retry capsule unavailable")
	}
	return r, nil
}

func (t *deliveryTracker) readRecordFile(name string) (*retryRecord, error) {
	b, err := readOwnerFile(t.cache, name, retryRecordLimit)
	if err != nil {
		return nil, err
	}
	n := t.aead.NonceSize()
	if len(b) < n+t.aead.Overhead() {
		return nil, errors.New("invalid retry capsule")
	}
	plain, err := t.aead.Open(nil, b[:n], b[n:], []byte(name))
	if err != nil {
		return nil, err
	}
	var r retryRecord
	if err = json.Unmarshal(plain, &r); err != nil {
		return nil, err
	}
	if r.MessageID == "" || retryFilename(r.MessageID) != name || !approvalIDPattern.MatchString(r.ApprovalID) || r.Created.IsZero() || !t.now().UTC().Before(r.Created.Add(retryWindow)) || r.Created.After(t.now().UTC().Add(time.Minute)) {
		return nil, errors.New("retry capsule expired or invalid")
	}
	// Do not recover a payload if the owner removed its approval marker, or
	// if it cannot be tied to an existing, one-use approval reservation.
	marker, err := readOwnerFile(t.dir, r.ApprovalID+".json", 65536)
	var approved outboundReceipt
	if err != nil || json.Unmarshal(marker, &approved) != nil || approved.ApprovalID != r.ApprovalID || approved.MessageID != r.MessageID || approved.Status != "attempt_reserved_delivery_unknown" {
		return nil, errors.New("approved retry reservation unavailable")
	}
	return &r, nil
}

func (t *deliveryTracker) saveRecord(r *retryRecord) error {
	plain, err := json.Marshal(r)
	if err != nil {
		return err
	}
	nonce := make([]byte, t.aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	name := retryFilename(r.MessageID)
	sealed := t.aead.Seal(nonce, nonce, plain, []byte(name))
	if len(sealed) > retryRecordLimit {
		return errors.New("retry capsule exceeds limit")
	}
	return writeOwnerFile(t.cache, name, sealed)
}

func (t *deliveryTracker) cleanup() {
	t.mu.Lock()
	defer t.mu.Unlock()
	// A process killed during an atomic replacement can leave a temporary
	// file. Its content is encrypted or metadata-only, and is also bounded.
	for _, dir := range []string{t.dir, t.cache} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), ".delivery-") {
				continue
			}
			suffix := strings.TrimPrefix(e.Name(), ".delivery-")
			if suffix == "" || strings.IndexFunc(suffix, func(c rune) bool { return c < '0' || c > '9' }) >= 0 {
				continue
			}
			info, err := e.Info()
			if err == nil && info.Mode().IsRegular() && !t.now().Before(info.ModTime().Add(retryWindow)) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	entries, err := os.ReadDir(t.cache)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		// No symlinks, key files, journals or unrecognized paths are removed.
		if len(name) != 68 || !strings.HasSuffix(name, ".enc") {
			continue
		}
		if _, err = hex.DecodeString(name[:64]); err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		// Metadata mtime is only a cleanup optimization: expiration is enforced
		// independently by the encrypted Created value during every read.
		if !t.now().Before(info.ModTime().Add(retryWindow)) {
			_ = os.Remove(filepath.Join(t.cache, name))
			continue
		}
		b, err := readOwnerFile(t.cache, name, retryRecordLimit)
		if err != nil {
			continue
		}
		n := t.aead.NonceSize()
		if len(b) < n+t.aead.Overhead() {
			continue
		}
		plain, err := t.aead.Open(nil, b[:n], b[n:], []byte(name))
		if err != nil {
			continue
		}
		var r retryRecord
		if json.Unmarshal(plain, &r) == nil && !r.Created.IsZero() && !t.now().Before(r.Created.Add(retryWindow)) {
			_ = os.Remove(filepath.Join(t.cache, name))
		}
	}
}

func jidStrings(ids ...types.JID) []string {
	var result []string
	for _, id := range ids {
		if id.IsEmpty() {
			continue
		}
		plain := id.ToNonAD().String()
		if !hasString(result, plain) {
			result = append(result, plain)
		}
	}
	return result
}
func hasString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
func containsJID(values []string, id types.JID) bool {
	return !id.IsEmpty() && hasString(values, id.ToNonAD().String())
}
func sameAccount(approved, current []string) bool {
	for _, id := range current {
		if hasString(approved, id) {
			return true
		}
	}
	return false
}
func recipientIndex(sets [][]string, sender types.JID) int {
	for i, ids := range sets {
		if containsJID(ids, sender) {
			return i
		}
	}
	return -1
}

func (r *retryRecord) delivery() deliveryStatus {
	s := deliveryStatus{MessageID: r.MessageID, DeliveryState: "pending", Group: r.Group, ExpectedCount: len(r.Recipients), RetryRequests: r.RetryCount, OwnRetryRequests: r.OwnRetries, RetryAvailable: len(r.Payload) > 0 && !r.Group && (r.RetryCount < retryLimit || r.OwnRetries < retryLimit)}
	for _, state := range r.States {
		if state == "delivered" || state == "read" {
			s.DeliveredCount++
		}
		if state == "read" {
			s.ReadCount++
		}
	}
	if r.Group && s.DeliveredCount > 0 {
		s.DeliveryState = "group_receipts_observed"
	} else if !r.Group && s.ReadCount > 0 {
		s.DeliveryState = "read"
	} else if !r.Group && s.DeliveredCount > 0 {
		s.DeliveryState = "delivered"
	}
	return s
}
func (t *deliveryTracker) saveSnapshot(r *retryRecord) error {
	b, err := json.Marshal(r.delivery())
	if err != nil {
		return err
	}
	return writeOwnerFile(t.dir, r.ApprovalID+".delivery.json", b)
}
func (t *deliveryTracker) register(r *retryRecord) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r.Created = t.now().UTC()
	if r.States == nil {
		r.States = make(map[int]string)
	}
	if err := t.saveRecord(r); err != nil {
		return err
	}
	return t.saveSnapshot(r)
}

// Trust only the actual receipt Sender and Chat (not caller-provided aliases).
// The approved PN/LID pairs were checked against WhatsApp at initial send.
func (r *retryRecord) applyReceipt(e *events.Receipt, own []string) bool {
	if !sameAccount(r.Own, own) || !containsJID(r.Chat, e.Chat) || e.IsGroup != r.Group || e.IsFromMe || containsJID(r.Own, e.Sender) || containsJID(own, e.Sender) {
		return false
	}
	if e.Type != types.ReceiptTypeDelivered && e.Type != types.ReceiptTypeRead {
		return false
	}
	i := recipientIndex(r.Recipients, e.Sender)
	if i < 0 {
		return false
	}
	state := "delivered"
	if e.Type == types.ReceiptTypeRead {
		state = "read"
	}
	if r.States[i] == state || r.States[i] == "read" {
		return false
	}
	if r.States == nil {
		r.States = make(map[int]string)
	}
	r.States[i] = state
	return true
}
func (t *deliveryTracker) receipt(e *events.Receipt, own []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range e.MessageIDs {
		r, err := t.readRecord(id)
		if err != nil || !r.applyReceipt(e, own) {
			continue
		}
		if t.saveRecord(r) != nil || t.saveSnapshot(r) != nil {
			log.Print("outbound receipt could not be persisted")
		}
	}
}

// For group sends track receipts only: do not retry to a possibly changed
// membership using an old approved audience. For direct sends only the exact
// approved recipient or this account's other devices can request recovery.
func (r *retryRecord) canRetry(requester, chat types.JID, own []string) (bool, bool) {
	if r.Group || !sameAccount(r.Own, own) || !containsJID(r.Chat, chat) || len(r.Payload) == 0 {
		return false, false
	}
	if containsJID(r.Own, requester) && containsJID(own, requester) {
		return r.OwnRetries < retryLimit, true
	}
	if recipientIndex(r.Recipients, requester) >= 0 {
		return r.RetryCount < retryLimit, false
	}
	return false, false
}
func (t *deliveryTracker) messageForRetry(requester, chat types.JID, id string, own []string) *waE2E.Message {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.readRecord(id)
	if err != nil {
		return nil
	}
	if ok, _ := r.canRetry(requester, chat, own); !ok {
		return nil
	}
	m := new(waE2E.Message)
	if proto.Unmarshal(r.Payload, m) != nil {
		return nil
	}
	return m
}
func (t *deliveryTracker) authorizeRetry(e *events.Receipt, id string, count int, m *waE2E.Message, own []string) bool {
	if e == nil || e.Type != types.ReceiptTypeRetry || e.IsGroup || count < 1 || count > retryLimit || m == nil || !hasString(e.MessageIDs, id) {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.readRecord(id)
	if err != nil {
		return false
	}
	ok, ownDevice := r.canRetry(e.Sender, e.Chat, own)
	if !ok || ownDevice != e.IsFromMe {
		return false
	}
	original := new(waE2E.Message)
	if proto.Unmarshal(r.Payload, original) != nil {
		return false
	}
	if ownDevice {
		wrapped := m.GetDeviceSentMessage()
		if wrapped == nil || !hasString(r.Chat, wrapped.GetDestinationJID()) {
			return false
		}
		m = wrapped.GetMessage()
	}
	if !proto.Equal(original, m) {
		return false
	}
	if ownDevice {
		r.OwnRetries++
	} else {
		r.RetryCount++
	}
	// Reserve bounded protocol retries before allowing the library to transmit
	// (same ID and payload, no new approval or SendMessage call).
	return t.saveRecord(r) == nil && t.saveSnapshot(r) == nil
}

// Observed local deletion/revocation/edits must not resurrect the old payload.
// The approval tombstone and aggregate audit status remain; no content does.
func (t *deliveryTracker) disableRecord(r *retryRecord) {
	r.Payload = nil
	// Replace with a durable payload-free capsule first (even if unlink is
	// interrupted). If storage fails, still try unlinking the original.
	replaced := t.saveRecord(r) == nil
	if err := os.Remove(filepath.Join(t.cache, retryFilename(r.MessageID))); err != nil && !errors.Is(err, os.ErrNotExist) && !replaced {
		log.Print("outbound retry payload deletion failed")
	}
	if t.saveSnapshot(r) != nil {
		log.Print("outbound deletion status unavailable")
	}
}
func (t *deliveryTracker) deleteMessage(chat types.JID, id string, own []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, err := t.readRecord(id)
	if err == nil && sameAccount(r.Own, own) && containsJID(r.Chat, chat) {
		t.disableRecord(r)
	}
}
func (t *deliveryTracker) deleteChat(chat types.JID, own []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	entries, err := os.ReadDir(t.cache)
	if err != nil {
		return
	}
	for _, e := range entries {
		if len(e.Name()) != 68 || !strings.HasSuffix(e.Name(), ".enc") {
			continue
		}
		r, err := t.readRecordFile(e.Name())
		if err == nil && sameAccount(r.Own, own) && containsJID(r.Chat, chat) {
			t.disableRecord(r)
		}
	}
}

func (t *deliveryTracker) bind(client *whatsmeow.Client, ctx context.Context) (func(), error) {
	release, err := lockDeliveryFile(filepath.Join(t.cache, ".tracker.lock"))
	if err != nil {
		return nil, err
	}
	// Cancel the cleanup goroutine and wait for it before unlocking the cache.
	cleanupCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	own := func() []string { return jidStrings(client.Store.GetJID(), client.Store.GetLID()) }
	client.GetMessageForRetry = func(requester, chat types.JID, id types.MessageID) *waE2E.Message {
		return t.messageForRetry(requester, chat, id, own())
	}
	client.PreRetryCallback = func(e *events.Receipt, id types.MessageID, count int, m *waE2E.Message) bool {
		return t.authorizeRetry(e, id, count, m, own())
	}
	client.AddEventHandler(func(event any) {
		switch e := event.(type) {
		case *events.Receipt:
			t.receipt(e, own())
		case *events.DeleteForMe:
			if e.IsFromMe {
				t.deleteMessage(e.ChatJID, e.MessageID, own())
			}
		case *events.ClearChat:
			t.deleteChat(e.JID, own())
		case *events.DeleteChat:
			t.deleteChat(e.JID, own())
		case *events.Message:
			p := e.Message.GetProtocolMessage()
			if e.Info.IsFromMe && containsJID(own(), e.Info.Sender) && p != nil && p.GetKey().GetFromMe() && (p.GetType() == waE2E.ProtocolMessage_REVOKE || p.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT) {
				t.deleteMessage(e.Info.Chat, p.GetKey().GetID(), own())
			}
		}
	})
	t.cleanup()
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-cleanupCtx.Done():
				return
			case <-ticker.C:
				t.cleanup()
			}
		}
	}()
	return func() { stop(); <-done; release() }, nil
}

func loadOutboundStatus(dir, id string) (outboundReceipt, deliveryStatus, error) {
	if !filepath.IsAbs(dir) || !approvalIDPattern.MatchString(id) {
		return outboundReceipt{}, deliveryStatus{}, errors.New("expected exact approval ID")
	}
	data, err := readOwnerFile(dir, id+".json", 65536)
	if err != nil {
		return outboundReceipt{}, deliveryStatus{}, errors.New("approval status unavailable")
	}
	var rec outboundReceipt
	if json.Unmarshal(data, &rec) != nil || rec.ApprovalID != id || rec.MessageID == "" || rec.Status != "attempt_reserved_delivery_unknown" {
		return rec, deliveryStatus{}, errors.New("invalid approval journal")
	}
	accepted, err := readOwnerFile(dir, id+".accepted.json", 65536)
	if err == nil {
		var a outboundReceipt
		if json.Unmarshal(accepted, &a) != nil || a.ApprovalID != id || a.MessageID != rec.MessageID || a.Fingerprint != rec.Fingerprint || a.Status != "accepted_by_whatsapp" {
			return rec, deliveryStatus{}, errors.New("invalid server acknowledgement journal")
		}
		rec = a
	} else if !errors.Is(err, os.ErrNotExist) {
		return rec, deliveryStatus{}, errors.New("server acknowledgement unavailable")
	}
	status := deliveryStatus{MessageID: rec.MessageID, DeliveryState: "unknown"}
	if rec.Status == "accepted_by_whatsapp" {
		status.DeliveryState = "pending"
	}
	b, err := readOwnerFile(dir, id+".delivery.json", 65536)
	if err == nil {
		if json.Unmarshal(b, &status) != nil || status.MessageID != rec.MessageID {
			return rec, deliveryStatus{}, errors.New("invalid delivery journal")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return rec, deliveryStatus{}, errors.New("delivery journal unavailable")
	}
	// The snapshot is metadata only; availability must come from an unexpired capsule.
	status.RetryAvailable = false
	// Recover the newest state if interrupted between capsule and snapshot writes.
	if tracker, e := openDeliveryTracker(dir, false); e == nil {
		if r, e := tracker.readRecord(rec.MessageID); e == nil && r.ApprovalID == id {
			status = r.delivery()
		}
	}
	return rec, status, nil
}

func outputOutboundStatus(dir, id string) error {
	rec, status, err := loadOutboundStatus(dir, id)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		outboundReceipt
		Delivery deliveryStatus `json:"delivery"`
	}{rec, status})
}
