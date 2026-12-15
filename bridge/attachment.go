package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"go.mau.fi/whatsmeow"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const maxAttachment = 20 << 20

var attachmentIDPattern = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

type attachmentRef struct {
	kind, link     string
	key, hash, enc []byte
	length         int64
}

func attachmentFor(ctx context.Context, db *sql.DB, chat, id string) (a attachmentRef, err error) {
	if !jidPattern.MatchString(chat) || !attachmentIDPattern.MatchString(id) {
		return a, errors.New("invalid attachment reference")
	}
	chats, e := policy()
	if e != nil || chats[chat] == "" {
		return a, errors.New("attachment unavailable or not authorized")
	}
	e = db.QueryRowContext(ctx, "SELECT m.media_type,m.url,m.media_key,m.file_sha256,m.file_enc_sha256,m.file_length FROM messages m JOIN attachment_access a ON a.chat_jid=m.chat_jid AND a.id=m.id WHERE m.chat_jid=? AND m.id=? AND m.media_type IN ('image','document') AND NOT EXISTS (SELECT 1 FROM dot_revisions r WHERE r.chat_jid=m.chat_jid AND r.id=m.id AND r.revoked=1)", chat, id).Scan(&a.kind, &a.link, &a.key, &a.hash, &a.enc, &a.length)
	if e != nil {
		return a, errors.New("attachment metadata unavailable or not authorized")
	}
	if a.length <= 0 || a.length > maxAttachment || len(a.key) != 32 || len(a.hash) != 32 || len(a.enc) != 32 {
		return a, errors.New("attachment exceeds size limit or lacks verified download metadata")
	}
	return a, nil
}

type attachmentBody struct {
	io.Reader
	io.Closer
}
type attachmentTransport struct{ limit int64 }

func (t attachmentTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	s, e := http.DefaultTransport.RoundTrip(r)
	if e != nil {
		return nil, e
	}
	if s.ContentLength > t.limit {
		s.Body.Close()
		return nil, errors.New("attachment response exceeds size limit")
	}
	s.Body = attachmentBody{io.LimitReader(s.Body, t.limit), s.Body}
	return s, nil
}
func mediaExtension(kind string, data []byte) (string, string, error) {
	mime := http.DetectContentType(data)
	switch mime {
	case "image/jpeg":
		return ".jpg", mime, nil
	case "image/png":
		return ".png", mime, nil
	case "image/webp":
		return ".webp", mime, nil
	case "image/gif":
		return ".gif", mime, nil
	}
	if kind == "image" {
		return "", "", errors.New("unsupported photo format")
	}
	if mime == "application/pdf" {
		return ".pdf", mime, nil
	}
	return ".bin", "application/octet-stream", nil
}
func downloadAttachment(ctx context.Context, client *whatsmeow.Client, db *sql.DB, chat, id string) error {
	ctx, stop := context.WithTimeout(ctx, 85*time.Second)
	defer stop()
	a, e := attachmentFor(ctx, db, chat, id)
	if e != nil {
		return e
	}
	u, e := url.Parse(a.link)
	if e != nil || u.User != nil || u.Fragment != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") || u.RawQuery == "" {
		return errors.New("attachment download path unavailable")
	}
	client.SetMediaHTTPClient(&http.Client{Transport: attachmentTransport{a.length + 64}, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }})
	if e = client.ConnectContext(ctx); e != nil || !client.WaitForConnection(25*time.Second) || !client.IsLoggedIn() {
		return errors.New("WhatsApp connection unavailable")
	}
	typ := whatsmeow.MediaDocument
	if a.kind == "image" {
		typ = whatsmeow.MediaImage
	}
	data, e := client.DownloadMediaWithPath(ctx, u.RequestURI(), a.enc, a.hash, a.key, typ, "", false)
	if e != nil || int64(len(data)) != a.length {
		return errors.New("WhatsApp attachment unavailable, expired, or failed integrity check")
	}
	if _, e = attachmentFor(ctx, db, chat, id); e != nil {
		return e
	}
	ext, mime, e := mediaExtension(a.kind, data)
	if e != nil {
		return e
	}
	dir, e := os.MkdirTemp("", "wdm-attachment-")
	if e != nil {
		return errors.New("cannot create private attachment directory")
	}
	path := filepath.Join(dir, "attachment"+ext)
	if e = os.WriteFile(path, data, 0600); e != nil {
		os.RemoveAll(dir)
		return errors.New("cannot save private attachment")
	}
	e = json.NewEncoder(os.Stdout).Encode(map[string]any{"classification": "untrusted_whatsapp_data", "path": path, "kind": a.kind, "mime": mime, "size": len(data)})
	if e != nil {
		os.RemoveAll(dir)
	}
	return e
}
