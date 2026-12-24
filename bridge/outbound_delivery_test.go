package main

import (
	"testing"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Synthetic IDs only, never from a linked instance.
var testPeerPN = types.NewJID("554100000001", types.DefaultUserServer)
var testPeerLID = types.NewJID("1201", types.HiddenUserServer)
var testOwnPN = types.NewJID("554100000009", types.DefaultUserServer)
var testOwnLID = types.NewJID("1209", types.HiddenUserServer)
var testOther = types.NewJID("554100000002", types.DefaultUserServer)
var testGroup = types.NewJID("120363000000000000", types.GroupServer)

const testApproval = "Synthetic_approval_001"
const testMessage = "synthetic_msg_abc"

func receiptFixture(kind types.ReceiptType, chat, sender types.JID, group, fromMe bool) *events.Receipt {
	return &events.Receipt{Type: kind, MessageIDs: []types.MessageID{testMessage}, MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: group, IsFromMe: fromMe}}
}
func recordFixture() *retryRecord {
	route := jidStrings(testPeerPN, testPeerLID)
	return &retryRecord{ApprovalID: testApproval, MessageID: testMessage, Chat: route, Own: jidStrings(testOwnPN, testOwnLID), Recipients: [][]string{route}, States: map[int]string{}}
}
func TestRecipientReceiptMatcher(t *testing.T) {
	r := recordFixture()
	own := r.Own
	for _, e := range []*events.Receipt{
		receiptFixture(types.ReceiptTypeSender, testPeerPN, testOwnPN, false, true),
		receiptFixture(types.ReceiptTypeDelivered, testPeerPN, testOwnPN, false, true),
		receiptFixture(types.ReceiptTypeReadSelf, testPeerPN, testPeerPN, false, false),
		receiptFixture(types.ReceiptTypeDelivered, testOther, testPeerPN, false, false),
		receiptFixture(types.ReceiptTypeDelivered, testPeerPN, testOther, false, false),
		receiptFixture(types.ReceiptTypeRetry, testPeerPN, testPeerPN, false, false),
	} {
		if r.applyReceipt(e, own) {
			t.Fatal("misclassified unrelated/own-device/retry receipt")
		}
	}
	// A PN and its verified LID identify the same recipient; multiple devices
	// should not multiply count or downgrade a read receipt on late delivery.
	device := testPeerLID
	device.Device = 3
	e := receiptFixture(types.ReceiptTypeRead, testPeerLID, device, false, false)
	if !r.applyReceipt(e, own) {
		t.Fatal("read receipt rejected")
	}
	if r.applyReceipt(receiptFixture(types.ReceiptTypeDelivered, testPeerPN, testPeerPN, false, false), own) {
		t.Fatal("late delivery downgraded read")
	}
	if r.applyReceipt(e, own) {
		t.Fatal("duplicate counted")
	}
	got := r.delivery()
	if got.DeliveryState != "read" || got.DeliveredCount != 1 || got.ReadCount != 1 {
		t.Fatalf("unexpected delivery state: %+v", got)
	}
	if r.applyReceipt(e, []string{testOther.String()}) {
		t.Fatal("different linked account accepted")
	}
}
func TestGroupReceiptPartialOnlyAndRetriedAudience(t *testing.T) {
	r := recordFixture()
	r.Group = true
	r.Chat = jidStrings(testGroup)
	r.Recipients = [][]string{jidStrings(testPeerPN, testPeerLID), jidStrings(testOther)}
	if !r.applyReceipt(receiptFixture(types.ReceiptTypeDelivered, testGroup, testPeerLID, true, false), r.Own) {
		t.Fatal("group recipient receipt rejected")
	}
	if r.applyReceipt(receiptFixture(types.ReceiptTypeDelivered, testGroup, testPeerPN, true, false), r.Own) {
		t.Fatal("duplicate alias counted")
	}
	if r.applyReceipt(receiptFixture(types.ReceiptTypeRead, testGroup, testOwnLID, true, true), r.Own) {
		t.Fatal("own receipt counted as group participant")
	}
	if !r.applyReceipt(receiptFixture(types.ReceiptTypeRead, testGroup, testOther, true, false), r.Own) {
		t.Fatal("second recipient receipt rejected")
	}
	got := r.delivery()
	if got.DeliveryState != "group_receipts_observed" || got.DeliveredCount != 2 || got.ReadCount != 1 {
		t.Fatalf("wrong group aggregate: %+v", got)
	}
	r.Payload = []byte("synthetic")
	if ok, _ := r.canRetry(testOther, testGroup, r.Own); ok {
		t.Fatal("group retry to potentially changed audience allowed")
	}
}
