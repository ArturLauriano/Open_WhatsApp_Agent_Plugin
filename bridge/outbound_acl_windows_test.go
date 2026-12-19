package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Windows CI runs as the configured owner. Install the same inheritable ACL
// used by admin_setup.py instead of assuming the runner's temp ACL is private.
func setTestAttachmentACL(t *testing.T, p string, directory, widened bool) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	flags := ""
	if directory {
		flags = "OICI"
	}
	acl := fmt.Sprintf("D:P(A;%s;FA;;;%s)(A;%s;FA;;;SY)", flags, user.User.Sid.String(), flags)
	if widened {
		acl += fmt.Sprintf("(A;%s;FR;;;WD)", flags)
	}
	sd, err := windows.SecurityDescriptorFromString(acl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsApprovedAttachmentACLAndHash(t *testing.T) {
	state := t.TempDir()
	stage := filepath.Join(state, "outbound-staging")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	setTestAttachmentACL(t, stage, true, false)
	data := []byte("%PDF-1.7\nsynthetic Windows fixture")
	file := filepath.Join(stage, "synthetic.pdf")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	req := &approvedAttachment{Name: "synthetic.pdf", Mode: "document", SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	got, err := readApprovedAttachment(state, req)
	if err != nil || got == nil || string(got.bytes) != string(data) || got.MIME != "application/pdf" {
		t.Fatalf("inherited private ACL should work without changing bytes: %v", err)
	}
	wrongHash := *req
	wrongHash.SHA256 = strings.Repeat("a", 64)
	if _, err := readApprovedAttachment(state, &wrongHash); err == nil {
		t.Fatal("unapproved bytes were accepted")
	}
	setTestAttachmentACL(t, file, false, true)
	if _, err := readApprovedAttachment(state, req); err == nil {
		t.Fatal("file with an Everyone allow ACE was accepted")
	}
	setTestAttachmentACL(t, file, false, false)
	setTestAttachmentACL(t, stage, true, true)
	if _, err := readApprovedAttachment(state, req); err == nil {
		t.Fatal("folder with an Everyone allow ACE was accepted")
	}
	setTestAttachmentACL(t, stage, true, false)
	t.Run("reparse point", func(t *testing.T) {
		if err := os.Symlink(file, filepath.Join(stage, "alias.pdf")); err != nil {
			t.Skipf("runner cannot create symbolic links: %v", err)
		}
		byLink := *req
		byLink.Name = "alias.pdf"
		if _, err := readApprovedAttachment(state, &byLink); err == nil {
			t.Fatal("attachment symlink was followed")
		}
	})
}
