package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

func TestApprovedTextPreserved(t *testing.T) {
	q, err := parseApprovedMessage(strings.NewReader(`{"approval_id":"Sentinel_valid_1234","phone":"554100000000","text":"Olá.\nDuas linhas.  "}`))
	if err != nil || q.Text != "Olá.\nDuas linhas.  " {
		t.Fatalf("approved text changed or rejected: %v", err)
	}
	for _, bad := range []string{
		`{"approval_id":"../untrusted","phone":"554100000000","text":"a"}`,
		`{"approval_id":"Sentinel_valid_1234","phone":"554100000000@g.us","text":"a"}`,
		`{"approval_id":"Sentinel_valid_1234","phone":"554100000000","text":" "}`,
		`{"approval_id":"Sentinel_valid_1234","phone":"554100000000","text":"a","bulk":true}`,
		`{"approval_id":"Sentinel_valid_1234","phone":"554100000000","text":"a"}{}`,
	} {
		if _, err := parseApprovedMessage(strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted invalid input: %s", bad)
		}
	}
}

func TestExactBusinessRecipient(t *testing.T) {
	phone := "554100000000"
	pn := types.NewJID(phone, types.DefaultUserServer)
	lid := types.NewJID("123", types.HiddenUserServer)
	valid := types.IsOnWhatsAppResponse{IsIn: true, JID: lid, PhoneNumber: pn}
	if got, err := exactRecipient(phone, []types.IsOnWhatsAppResponse{valid}); err != nil || got != pn {
		t.Fatalf("rejected exact mapped contact: %v", err)
	}
	for _, matches := range [][]types.IsOnWhatsAppResponse{
		nil, {valid, valid}, {{IsIn: true, JID: lid}}, {{IsIn: true, JID: types.NewJID("554100000001", types.DefaultUserServer)}},
	} {
		if _, err := exactRecipient(phone, matches); err == nil {
			t.Fatal("allowed unmatched recipient")
		}
	}
}

func TestOneUseApproval(t *testing.T) {
	dir := t.TempDir()
	q := approvedMessage{ApprovalID: "Sentinel_valid_1234", Phone: "554100000000", Text: "do not keep body in the journal"}
	rec, err := claimOutbound(dir, q, "first")
	if err != nil || rec.MessageID != "first" {
		t.Fatalf("failed first claim: %v", err)
	}
	q.Text = "changed text"
	if _, err := claimOutbound(dir, q, "second"); err == nil {
		t.Fatal("approval reused")
	}
	b, err := os.ReadFile(filepath.Join(dir, q.ApprovalID+".json"))
	if err != nil || strings.Contains(string(b), "keep body") || strings.Contains(string(b), q.Phone) {
		t.Fatal("raw private data in journal")
	}
}

func TestGroupRouteRequiresOneExactApprovedDestination(t *testing.T) {
	const group = "120363000000000000@g.us"
	const base = `{"approval_id":"Sentinel_valid_1234","text":"Olá",`
	valid, err := parseApprovedMessage(strings.NewReader(base + `"group":"` + group + `","group_name":"Equipe 🧪"}`))
	if err != nil || valid.Group != group || valid.GroupName != "Equipe 🧪" || valid.Phone != "" {
		t.Fatalf("invalid group route: %v", err)
	}
	for _, suffix := range []string{
		`"group":"` + group + `"}`,
		`"group":"` + group + `","group_name":"Equipe","phone":"554100000000"}`,
		`"group":"123456789@s.whatsapp.net","group_name":"Equipe"}`,
		`"group":"` + group + `","group_name":" "}`,
	} {
		if _, err := parseApprovedMessage(strings.NewReader(base + suffix)); err == nil {
			t.Fatalf("accepted invalid group route: %s", suffix)
		}
	}
	if _, err := groupDestination(group, nil); err == nil {
		t.Fatal("group not on allowlist was accepted")
	}
	to, err := groupDestination(group, map[string]string{group: "Allowed alias"})
	if err != nil || to.String() != group {
		t.Fatal("exact allowed group rejected")
	}
	dir := t.TempDir()
	if _, err := claimOutbound(dir, valid, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := claimOutbound(dir, approvedMessage{ApprovalID: valid.ApprovalID, Phone: "554100000000", Text: valid.Text}, "second"); err == nil {
		t.Fatal("approval reuse across group and phone")
	}
}

func TestCheckGroupMembershipAndLiveTitle(t *testing.T) {
	to := types.NewJID("120363000000000000", types.GroupServer)
	own := types.NewJID("12345", types.HiddenUserServer)
	info := &types.GroupInfo{JID: to, GroupName: types.GroupName{Name: "Equipe"}, Participants: []types.GroupParticipant{{LID: own}}}
	if err := checkGroup(info, to, types.EmptyJID, own, "Equipe"); err != nil {
		t.Fatal(err)
	}
	if err := checkGroup(info, to, types.EmptyJID, own, "Outro"); err == nil {
		t.Fatal("allowed renamed group")
	}
	if err := checkGroup(info, to, types.EmptyJID, types.EmptyJID, "Equipe"); err == nil {
		t.Fatal("allowed unverified membership")
	}
	info.IsAnnounce = true
	if err := checkGroup(info, to, types.EmptyJID, own, "Equipe"); err == nil {
		t.Fatal("allowed posting without required admin status")
	}
	info.Participants[0].IsAdmin = true
	if err := checkGroup(info, to, types.EmptyJID, own, "Equipe"); err != nil {
		t.Fatal(err)
	}
	info.Suspended = true
	if err := checkGroup(info, to, types.EmptyJID, own, "Equipe"); err == nil {
		t.Fatal("allowed suspended group")
	}
}
