package main

import (
	"crypto/sha256"
	"fmt"
	"go.mau.fi/whatsmeow"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApprovedMediaBytesBinding(t *testing.T) {
	state := t.TempDir()
	staging := filepath.Join(state, "outbound-staging")
	if e := os.Mkdir(staging, 0700); e != nil {
		t.Fatal(e)
	}
	file := []byte("%PDF-1.7\nfixture")
	a := &approvedAttachment{Name: "Sample.pdf", Mode: "document", SHA256: fmt.Sprintf("%x", sha256.Sum256(file))}
	p := filepath.Join(staging, a.Name)
	if e := os.WriteFile(p, file, 0600); e != nil {
		t.Fatal(e)
	}
	m, e := readApprovedAttachment(state, a)
	if e != nil {
		t.Fatal(e)
	}
	r := whatsmeow.UploadResponse{URL: "https://example.invalid/media", DirectPath: "/test", FileLength: uint64(len(file))}
	d := m.payload(r, "sample caption").GetDocumentMessage()
	if d.GetMimetype() != "application/pdf" || d.GetFileName() != a.Name || d.GetCaption() != "sample caption" {
		t.Fatal("incorrect document payload")
	}
	a.Mode = "photo"
	if _, e = readApprovedAttachment(state, a); e == nil {
		t.Fatal("PDF accepted as photo")
	}
	a.Mode = "document"
	if e = os.Symlink(p, filepath.Join(staging, "alias.pdf")); e == nil {
		b := *a
		b.Name = "alias.pdf"
		if _, e = readApprovedAttachment(state, &b); e == nil {
			t.Fatal("symlink accepted")
		}
	}
	if e = os.WriteFile(p, []byte("different"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = readApprovedAttachment(state, a); e == nil {
		t.Fatal("changed attachment accepted")
	}
	if e = os.Truncate(p, outboundMediaLimit+1); e != nil {
		t.Fatal(e)
	}
	if _, e = readApprovedAttachment(state, a); e == nil {
		t.Fatal("oversized attachment accepted")
	}
	img := []byte{255, 216, 255, 224}
	a = &approvedAttachment{Name: "Photo.jpg", Mode: "photo", SHA256: fmt.Sprintf("%x", sha256.Sum256(img))}
	if e = os.WriteFile(filepath.Join(staging, a.Name), img, 0600); e != nil {
		t.Fatal(e)
	}
	m, e = readApprovedAttachment(state, a)
	if e != nil {
		t.Fatal(e)
	}
	r.FileLength = uint64(len(img))
	i := m.payload(r, "").GetImageMessage()
	if i.GetMimetype() != "image/jpeg" || i.GetFileLength() != uint64(len(img)) {
		t.Fatal("incorrect photo payload")
	}
}
func TestApprovedMediaRequest(t *testing.T) {
	h := strings.Repeat("a", 64)
	raw := fmt.Sprintf("{\"approval_id\":\"Sentinel_1234567890abcdef\",\"phone\":\"551100000001\",\"attachment\":{\"name\":\"example.png\",\"sha256\":\"%s\",\"mode\":\"photo\"}}", h)
	q, e := parseApprovedMessage(strings.NewReader(raw))
	if e != nil || q.Attachment == nil || q.Attachment.Mode != "photo" {
		t.Fatalf("approval rejected: %v", e)
	}
	for _, bad := range []string{strings.Replace(raw, "example.png", "../example.png", 1), strings.Replace(raw, "photo", "video", 1), strings.Replace(raw, h, "not-a-hash", 1)} {
		if _, e = parseApprovedMessage(strings.NewReader(bad)); e == nil {
			t.Fatal("invalid media approved")
		}
	}
	dir := t.TempDir()
	r, e := claimOutbound(dir, q, "fixture-one")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = claimOutbound(dir, q, "fixture-two"); e == nil {
		t.Fatal("approval reused")
	}
	q.ApprovalID = "Sentinel_1234567890abcdee"
	q.Attachment.Mode = "document"
	r2, e := claimOutbound(dir, q, "fixture-three")
	if e != nil || r.Fingerprint == r2.Fingerprint {
		t.Fatal("fingerprint did not bind mode")
	}
}
