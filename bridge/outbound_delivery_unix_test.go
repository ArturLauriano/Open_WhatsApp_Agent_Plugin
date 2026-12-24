//go:build !windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func newTrackerFixture(t *testing.T) (*deliveryTracker, *retryRecord, *waE2E.Message) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "outbound")
	tracker, err := openDeliveryTracker(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	r := recordFixture()
	m := &waE2E.Message{Conversation: proto.String("synthetic approved secret body")}
	r.Payload, err = proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	q := approvedMessage{ApprovalID: r.ApprovalID, Phone: testPeerPN.User, Text: m.GetConversation()}
	if _, err = claimOutbound(dir, q, r.MessageID); err != nil {
		t.Fatal(err)
	}
	if err = tracker.register(r); err != nil {
		t.Fatal(err)
	}
	return tracker, r, m
}
func TestRetryAfterRestartAndProtocolScope(t *testing.T) {
	tracker, r, m := newTrackerFixture(t)
	b, err := os.ReadFile(filepath.Join(tracker.cache, retryFilename(r.MessageID)))
	if err != nil || strings.Contains(string(b), m.GetConversation()) || strings.Contains(string(b), testPeerPN.User) {
		t.Fatal("plaintext in retry capsule")
	}
	if b, err = os.ReadFile(filepath.Join(tracker.dir, r.ApprovalID+".delivery.json")); err != nil || strings.Contains(string(b), m.GetConversation()) || strings.Contains(string(b), testPeerPN.User) {
		t.Fatal("plaintext in status snapshot")
	}
	tracker, err = openDeliveryTracker(tracker.dir, false)
	if err != nil {
		t.Fatal(err)
	}
	got := tracker.messageForRetry(testPeerLID, testPeerLID, r.MessageID, r.Own)
	if !proto.Equal(got, m) {
		t.Fatal("original approved payload not recovered after reopening")
	}
	if tracker.messageForRetry(testOther, testPeerPN, r.MessageID, r.Own) != nil || tracker.messageForRetry(testPeerPN, testOther, r.MessageID, r.Own) != nil || tracker.messageForRetry(testPeerPN, testPeerPN, "different-id", r.Own) != nil {
		t.Fatal("retry leaked payload to wrong actor/chat/ID")
	}
	e := receiptFixture(types.ReceiptTypeRetry, testPeerLID, testPeerLID, false, false)
	wrong := &waE2E.Message{Conversation: proto.String("changed")}
	if tracker.authorizeRetry(e, r.MessageID, 1, wrong, r.Own) {
		t.Fatal("changed payload authorized")
	}
	if tracker.authorizeRetry(e, r.MessageID, 0, m, r.Own) || tracker.authorizeRetry(e, r.MessageID, 6, m, r.Own) {
		t.Fatal("invalid count authorized")
	}
	if !tracker.authorizeRetry(e, r.MessageID, 1, m, r.Own) {
		t.Fatal("approved protocol retry denied")
	}
	self := receiptFixture(types.ReceiptTypeRetry, testPeerLID, testOwnLID, false, true)
	wrapper := &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{DestinationJID: proto.String(testPeerLID.String()), Message: m}}
	if !tracker.authorizeRetry(self, r.MessageID, 1, wrapper, r.Own) {
		t.Fatal("authorized own-device retry denied")
	}
	wrapper.DeviceSentMessage.DestinationJID = proto.String(testOther.String())
	if tracker.authorizeRetry(self, r.MessageID, 2, wrapper, r.Own) {
		t.Fatal("changed own device destination authorized")
	}
	// Persisted reservation survives restarts, so a retry limit cannot be
	// reset by killing/relaunching the bridge.
	for i := 2; i <= retryLimit; i++ {
		tracker, err = openDeliveryTracker(tracker.dir, false)
		if err != nil || !tracker.authorizeRetry(e, r.MessageID, i, m, r.Own) {
			t.Fatalf("retry %d failed: %v", i, err)
		}
	}
	tracker, err = openDeliveryTracker(tracker.dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if tracker.authorizeRetry(e, r.MessageID, 1, m, r.Own) || tracker.messageForRetry(testPeerPN, testPeerPN, r.MessageID, r.Own) != nil {
		t.Fatal("persisted retry limit bypassed")
	}
	// The user-approval guard is independent of retry count or delivery stage.
	if _, err := claimOutbound(tracker.dir, approvedMessage{ApprovalID: r.ApprovalID, Phone: testPeerPN.User, Text: "different"}, "new-id"); err == nil {
		t.Fatal("approval reused")
	}
}
func TestStatusUncertainTransportAndReceiptMatching(t *testing.T) {
	tracker, r, _ := newTrackerFixture(t)
	rec, status, err := loadOutboundStatus(tracker.dir, r.ApprovalID)
	if err != nil || rec.Status != "attempt_reserved_delivery_unknown" || status.DeliveryState != "pending" {
		t.Fatalf("uncertain ACK lost: %v %+v %+v", err, rec, status)
	}
	e := receiptFixture(types.ReceiptTypeDelivered, testPeerLID, testPeerLID, false, false)
	e.MessageIDs = []types.MessageID{"another-id"}
	tracker.receipt(e, r.Own)
	_, status, err = loadOutboundStatus(tracker.dir, r.ApprovalID)
	if err != nil || status.DeliveredCount != 0 {
		t.Fatal("wrong message ID counted")
	}
	e.MessageIDs = []types.MessageID{r.MessageID}
	tracker.receipt(e, r.Own)
	rec, status, err = loadOutboundStatus(tracker.dir, r.ApprovalID)
	if err != nil || rec.Status != "attempt_reserved_delivery_unknown" || status.DeliveryState != "delivered" {
		t.Fatalf("delivery and ACK should remain distinct: %v %+v %+v", err, rec, status)
	}
	rec.Status = "accepted_by_whatsapp"
	b, _ := json.Marshal(rec)
	if err = os.WriteFile(filepath.Join(tracker.dir, r.ApprovalID+".accepted.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	tracker.receipt(receiptFixture(types.ReceiptTypeRead, testPeerPN, testPeerPN, false, false), r.Own)
	rec, status, err = loadOutboundStatus(tracker.dir, r.ApprovalID)
	if err != nil || rec.Status != "accepted_by_whatsapp" || status.DeliveryState != "read" {
		t.Fatalf("wrong accepted/read state: %v %+v %+v", err, rec, status)
	}
}
func TestRetryExpirationAndPrivacy(t *testing.T) {
	tracker, r, _ := newTrackerFixture(t)
	tracker.receipt(receiptFixture(types.ReceiptTypeRead, testPeerPN, testPeerLID, false, false), r.Own)
	tracker.now = func() time.Time { return time.Now().Add(retryWindow + time.Minute) }
	if tracker.messageForRetry(testPeerPN, testPeerPN, r.MessageID, r.Own) != nil {
		t.Fatal("expired payload recovered")
	}
	tracker.cleanup()
	if _, err := os.Stat(filepath.Join(tracker.cache, retryFilename(r.MessageID))); !os.IsNotExist(err) {
		t.Fatal("expired capsule remained after cleanup")
	}
	_, status, err := loadOutboundStatus(tracker.dir, r.ApprovalID)
	if err != nil || status.DeliveryState != "read" {
		t.Fatal("metadata status lost after payload expiration")
	}
	if err = os.Chmod(tracker.cache, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = openDeliveryTracker(tracker.dir, false); err == nil {
		t.Fatal("insecure cache accepted")
	}
}
func TestTamperedRetryCapsuleRejected(t *testing.T) {
	tracker, r, _ := newTrackerFixture(t)
	path := filepath.Join(tracker.cache, retryFilename(r.MessageID))
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)-1] ^= 1
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if tracker.messageForRetry(testPeerLID, testPeerPN, r.MessageID, r.Own) != nil {
		t.Fatal("tampered payload returned")
	}
}

func TestDeletionDisablesOldPayloadWithoutResettingApproval(t *testing.T) {
	tracker, r, m := newTrackerFixture(t)
	tracker.deleteMessage(testOther, r.MessageID, r.Own)
	if !proto.Equal(tracker.messageForRetry(testPeerPN, testPeerPN, r.MessageID, r.Own), m) {
		t.Fatal("unrelated deletion removed message")
	}
	tracker.deleteMessage(testPeerLID, r.MessageID, r.Own)
	if tracker.messageForRetry(testPeerPN, testPeerPN, r.MessageID, r.Own) != nil {
		t.Fatal("deleted payload could be retried")
	}
	_, status, err := loadOutboundStatus(tracker.dir, r.ApprovalID)
	if err != nil || status.RetryAvailable {
		t.Fatal("deleted payload reported available")
	}
	if _, err := claimOutbound(tracker.dir, approvedMessage{ApprovalID: r.ApprovalID, Phone: testPeerPN.User, Text: m.GetConversation()}, "new-id"); err == nil {
		t.Fatal("deletion reset approval guard")
	}
}

func TestMissingApprovalMarkerPreventsRetry(t *testing.T) {
	tracker, r, _ := newTrackerFixture(t)
	if err := os.Remove(filepath.Join(tracker.dir, r.ApprovalID+".json")); err != nil {
		t.Fatal(err)
	}
	if tracker.messageForRetry(testPeerPN, testPeerPN, r.MessageID, r.Own) != nil {
		t.Fatal("payload recoverable without its approval marker")
	}
}

func TestTrackerLockCannotBeAcquiredTwice(t *testing.T) {
	tracker, _, _ := newTrackerFixture(t)
	path := filepath.Join(tracker.cache, ".tracker.lock")
	first, err := lockDeliveryFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := lockDeliveryFile(path); err == nil {
		second()
		first()
		t.Fatal("second tracker lock unexpectedly acquired")
	}
	first()
	second, err := lockDeliveryFile(path)
	if err != nil {
		t.Fatal(err)
	}
	second()
}
