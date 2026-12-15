package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

const outboundMediaLimit = 20 << 20

var mediaHashPattern = regexp.MustCompile("^[a-f0-9]{64}$")

type approvedAttachment struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Mode   string `json:"mode"`
}

func validApprovedAttachment(a *approvedAttachment) bool {
	if a == nil {
		return true
	}
	return (a.Mode == "document" || a.Mode == "photo") && mediaHashPattern.MatchString(a.SHA256) &&
		utf8.ValidString(a.Name) && len(a.Name) > 0 && len(a.Name) <= 180 && a.Name == strings.TrimSpace(a.Name) &&
		a.Name[0] != '.' && !strings.ContainsAny(a.Name, "/\\:") && strings.IndexFunc(a.Name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}) < 0
}

type outboundMedia struct {
	name, mode, MIME string
	bytes            []byte
}

func readApprovedAttachment(state string, a *approvedAttachment) (*outboundMedia, error) {
	if a == nil {
		return nil, nil
	}
	if !validApprovedAttachment(a) || !filepath.IsAbs(state) {
		return nil, errors.New("invalid approved attachment; nothing sent")
	}
	staging := filepath.Join(state, "outbound-staging")
	folder, err := os.Lstat(staging)
	if err != nil || !folder.IsDir() || folder.Mode().Perm()&0077 != 0 {
		return nil, errors.New("private outbound staging folder required; nothing sent")
	}
	root, err := os.OpenRoot(staging)
	if err != nil {
		return nil, errors.New("cannot open outbound staging; nothing sent")
	}
	defer root.Close()
	info, err := root.Lstat(a.Name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() <= 0 || info.Size() > outboundMediaLimit {
		return nil, errors.New("expected a private regular staged file of at most 20 MiB; nothing sent")
	}
	f, err := root.Open(a.Name)
	if err != nil {
		return nil, errors.New("cannot open approved attachment; nothing sent")
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0077 != 0 {
		return nil, errors.New("staged file changed; nothing sent")
	}
	b, err := io.ReadAll(io.LimitReader(f, outboundMediaLimit+1))
	if err != nil || len(b) == 0 || len(b) > outboundMediaLimit {
		return nil, errors.New("cannot read approved attachment within limit; nothing sent")
	}
	hash := sha256.Sum256(b)
	if hex.EncodeToString(hash[:]) != a.SHA256 {
		return nil, errors.New("attachment differs from approved file; nothing sent")
	}
	mime := http.DetectContentType(b)
	if a.Mode == "photo" && mime != "image/jpeg" && mime != "image/png" && mime != "image/webp" {
		return nil, errors.New("photo must be JPEG, PNG or WebP; use document mode for other file types; nothing sent")
	}
	if a.Mode == "document" && mime != "application/pdf" && mime != "image/jpeg" && mime != "image/png" && mime != "image/webp" {
		mime = "application/octet-stream"
	}
	return &outboundMedia{name: a.Name, mode: a.Mode, MIME: mime, bytes: b}, nil
}
func (m *outboundMedia) payload(r whatsmeow.UploadResponse, caption string) *waE2E.Message {
	if m.mode == "photo" {
		return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{URL: &r.URL, DirectPath: &r.DirectPath, MediaKey: r.MediaKey, FileSHA256: r.FileSHA256, FileEncSHA256: r.FileEncSHA256, FileLength: &r.FileLength, Mimetype: proto.String(m.MIME), Caption: proto.String(caption)}}
	}
	return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{URL: &r.URL, DirectPath: &r.DirectPath, MediaKey: r.MediaKey, FileSHA256: r.FileSHA256, FileEncSHA256: r.FileEncSHA256, FileLength: &r.FileLength, Mimetype: proto.String(m.MIME), FileName: proto.String(m.name), Caption: proto.String(caption)}}
}
func (m *outboundMedia) upload(ctx context.Context, client *whatsmeow.Client, caption string) (*waE2E.Message, error) {
	kind := whatsmeow.MediaDocument
	if m.mode == "photo" {
		kind = whatsmeow.MediaImage
	}
	r, err := client.Upload(ctx, m.bytes, kind)
	if err != nil {
		return nil, errors.New("attachment upload failed; no message was sent; this approval is reserved, do not retry automatically")
	}
	return m.payload(r, caption), nil
}
