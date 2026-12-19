package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"go.mau.fi/whatsmeow"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func zipDocumentFixture(t *testing.T, members ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, member := range members {
		f, err := w.Create(member)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte("<test/>")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestApprovedDocumentFormats(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("outbound staging is POSIX-only; see TestWindowsApprovedAttachmentFailsClosed")
	}
	const generic = "application/octet-stream"
	types := "[Content_Types].xml"
	zipFile := zipDocumentFixture(t, types, "ppt/presentation.xml")
	for _, tc := range []struct {
		name string
		data []byte
		mime string
	}{
		{"Slides.PPTX", zipFile, "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
		{"Legacy.ppt", []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1, 0, 0}, "application/vnd.ms-powerpoint"},
		{"Text.docx", zipDocumentFixture(t, types, "word/document.xml"), "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
		{"Report.xlsx", zipDocumentFixture(t, types, "xl/workbook.xml"), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
		{"Arbitrary.unknown", []byte{0, 53, 42, 0}, generic},
		{"UnknownWithoutExtension", []byte("custom fixture"), generic},
		{"Archive.zip", zipFile, generic},
		{"Wrong.pptx", zipDocumentFixture(t, types, "word/document.xml"), generic},
		{"MissingTypes.pptx", zipDocumentFixture(t, "ppt/presentation.xml"), generic},
		{"Broken.pptx", []byte{'P', 'K', 3, 4, 1, 1, 1}, generic},
		{"Disguised.pptx", []byte("%PDF-1.7\nfixture"), "application/pdf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := t.TempDir()
			staging := filepath.Join(state, "outbound-staging")
			if err := os.Mkdir(staging, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(staging, tc.name), tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			a := &approvedAttachment{Name: tc.name, Mode: "document", SHA256: fmt.Sprintf("%x", sha256.Sum256(tc.data))}
			m, err := readApprovedAttachment(state, a)
			if err != nil {
				t.Fatal(err)
			}
			d := m.payload(whatsmeow.UploadResponse{FileLength: uint64(len(tc.data))}, "fixture").GetDocumentMessage()
			if d.GetMimetype() != tc.mime || d.GetFileName() != tc.name || d.GetCaption() != "fixture" || d.GetFileLength() != uint64(len(tc.data)) || !bytes.Equal(m.bytes, tc.data) {
				t.Fatalf("document changed or MIME mismatch: got %q, want %q", d.GetMimetype(), tc.mime)
			}
		})
	}
}

func TestApprovedMediaBytesBinding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("outbound staging is POSIX-only; see TestWindowsApprovedAttachmentFailsClosed")
	}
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

func TestWindowsApprovedAttachmentFailsClosed(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("native Windows attachment policy")
	}
	if _, err := readApprovedAttachment(t.TempDir(), &approvedAttachment{}); !errors.Is(err, errWindowsAttachment) {
		t.Fatalf("expected explicit rejection before opening staged files, got %v", err)
	}
	if data, err := readApprovedAttachment(t.TempDir(), nil); data != nil || err != nil {
		t.Fatalf("text-only request must remain valid: %v", err)
	}
}
