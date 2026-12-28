package main

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mdp/qrterminal/v3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func setting(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

var internationalPhone = regexp.MustCompile(`^[1-9][0-9]{6,14}$`)

func loadPairPhone() (string, error) {
	path := os.Getenv("WDM_PAIR_PHONE_FILE")
	if path == "" {
		return "", errors.New("private phone input file required")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("cannot read private phone input")
	}
	phone := strings.TrimPrefix(strings.TrimSpace(string(b)), "+")
	if !internationalPhone.MatchString(phone) {
		return "", errors.New("enter international phone number with country code, digits only")
	}
	return phone, nil
}

// Publish only protocol/revision metadata. Never expose build paths, module
// settings, environment, or the installed session state.
var buildRevision string // optional verified source revision supplied by an archive build

func buildProvenance() map[string]any {
	result := map[string]any{"history_protocol": 3}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && regexp.MustCompile("^[0-9a-f]{40,64}$").MatchString(setting.Value) {
				result["revision"] = setting.Value
			}
			if setting.Key == "vcs.modified" && (setting.Value == "true" || setting.Value == "false") {
				result["modified"] = setting.Value == "true"
			}
		}
	}
	if _, ok := result["revision"]; !ok && regexp.MustCompile("^[0-9a-f]{40,64}$").MatchString(buildRevision) {
		result["revision"] = buildRevision
	}
	return result
}

func workerAPI(client *whatsmeow.Client, db *sql.DB, token string, offline *atomic.Bool, syncState *syncDiagnostics) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		allowed, err := policy()
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		count, err := unresolvedDecryptions(db, allowed, time.Now())
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		backfill, failures := syncState.snapshot()
		json.NewEncoder(w).Encode(map[string]any{
			"connected": client.IsConnected() && client.IsLoggedIn(), "offline_ready": offline.Load(),
			"unresolved_decryptions": count, "processing_errors": failures, "backfill": backfill, "build": buildProvenance(),
		})
	})
	mux.HandleFunc("POST /audio", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Chat string
			ID   string
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q) != nil {
			w.WriteHeader(400)
			return
		}
		chats, err := policy()
		if err != nil || chats[q.Chat] == "" {
			w.WriteHeader(404)
			return
		}
		var link string
		var key, hash, enc []byte
		var length int64
		err = db.QueryRow("SELECT url,media_key,file_sha256,file_enc_sha256,coalesce(file_length,0) FROM messages WHERE chat_jid=? AND id=? AND media_type='audio'", q.Chat, q.ID).Scan(&link, &key, &hash, &enc, &length)
		if err != nil {
			w.WriteHeader(404)
			return
		}
		if length <= 0 || length > 64<<20 || len(key) != 32 || len(hash) != 32 || len(enc) != 32 {
			w.WriteHeader(422)
			return
		}
		u, err := url.Parse(link)
		if err != nil || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
			w.WriteHeader(422)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		data, err := client.DownloadMediaWithPath(ctx, u.RequestURI(), enc, hash, key, whatsmeow.MediaAudio, "", false)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		if int64(len(data)) != length {
			w.WriteHeader(422)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(data)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.WriteHeader(401)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if os.Getenv("WDM_BOUNDED_CYCLE") == "1" {
		timer := time.AfterFunc(190*time.Second, cancel)
		defer timer.Stop()
	}
	mode := "serve"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	// Version is safe to inspect before accessing any private state.
	if mode == "version" {
		return json.NewEncoder(os.Stdout).Encode(buildProvenance())
	}
	// This owner-only status command reads the private journal; it never opens
	// a WhatsApp connection, reads the message database or needs the allowlist.
	if mode == "send-status" {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 129))
		if err != nil || len(b) > 128 {
			return errors.New("expected exact approval ID")
		}
		return outputOutboundStatus(os.Getenv("WDM_OUTBOUND_JOURNAL"), strings.TrimSpace(string(b)))
	}
	chatsAtStartup, err := policy()
	if err != nil {
		return errors.New("allowlist unavailable or invalid")
	}
	attachmentMode := mode == "download-attachment"
	if attachmentMode && (len(os.Args) != 4 || !jidPattern.MatchString(os.Args[2]) || !attachmentIDPattern.MatchString(os.Args[3])) {
		return errors.New("expected exact chat and message ID")
	}
	var recovery explicitHistoryRequest
	recoveryMode := mode == "recover-history"
	if recoveryMode {
		recovery, err = parseExplicitHistory(os.Stdin, chatsAtStartup, time.Now())
		if err != nil {
			return err
		}
	}
	outboundMode := mode == "send-approved" || mode == "verify-recipient" || mode == "verify-group"
	var outboundRequest approvedMessage
	if outboundMode {
		outboundRequest, err = outboundInput(mode)
		if err != nil {
			return err
		}
	}
	switch mode {
	case "serve", "pair", "directory", "send-approved", "verify-recipient", "verify-group", "download-attachment", "recover-history":
	case "pair-code":
		if len(chatsAtStartup) == 0 {
			return errors.New("authorize chats first, or use pair-code-setup to link without collecting")
		}
	case "pair-code-setup":
		if len(chatsAtStartup) != 0 {
			return errors.New("pair-code-setup requires an empty allowlist")
		}
	default:
		return errors.New("expected serve, pair, pair-code, pair-code-setup or directory")
	}
	pairByCode := mode == "pair-code" || mode == "pair-code-setup"
	// A directory lookup on an already configured installation also receives
	// pending messages. Preserve authorized deliveries instead of acknowledging
	// and discarding them. Initial setup with an empty policy still collects none.
	collect := collectConfiguredMessages(mode, len(chatsAtStartup) != 0)
	backfillChat := os.Getenv("WDM_BACKFILL_CHAT")
	backfillAnchor := os.Getenv("WDM_BACKFILL_ANCHOR")
	if backfillAnchor != "" && (backfillChat == "" || !attachmentIDPattern.MatchString(backfillAnchor)) {
		return errors.New("history anchor unavailable")
	}
	if backfillChat != "" && (mode != "serve" || chatsAtStartup[backfillChat] == "") {
		return errors.New("history request unavailable")
	}
	if recoveryMode {
		backfillChat = recovery.Chat
	}
	syncState := newSyncDiagnostics(backfillChat)
	if recoveryMode {
		syncState.explicit = recovery.anchor()
		syncState.requestLimit = recovery.Count
	}
	messagesDB := setting("MESSAGES_DB", "/source/messages.db")
	releaseConnection, err := lockConnection(ctx, messagesDB)
	if err != nil {
		return err
	}
	defer releaseConnection()
	session, err := sqlstore.New(ctx, "sqlite", setting("SESSION_DB", "/session/whatsapp.db")+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)", nil)
	if err != nil {
		return errors.New("cannot initialize session store")
	}
	defer session.Close()
	device, err := session.GetFirstDevice(ctx)
	if err != nil {
		return errors.New("cannot read device")
	}
	client := whatsmeow.NewClient(device, nil)
	db, err := openMessages(messagesDB)
	if err != nil {
		return errors.New("cannot initialize message store")
	}
	defer db.Close()
	releaseDelivery := func() {}
	defer func() { client.Disconnect(); releaseDelivery() }()
	client.SynchronousAck = true
	// Never widen the retry scope to unrelated messages in the library cache.
	client.PreRetryCallback = func(*events.Receipt, types.MessageID, int, *waE2E.Message) bool { return false }
	var tracker *deliveryTracker
	if dir := os.Getenv("WDM_OUTBOUND_JOURNAL"); dir != "" {
		tracker, err = openDeliveryTracker(dir, mode == "send-approved")
		if err != nil && mode == "send-approved" {
			return errors.New("private delivery tracker unavailable; nothing sent")
		}
		if tracker != nil {
			release, bindErr := tracker.bind(client, ctx)
			if bindErr != nil {
				if mode == "send-approved" {
					return errors.New("private delivery tracker busy; nothing sent")
				}
				tracker = nil
			} else {
				releaseDelivery = release
			}
		}
	} else if mode == "send-approved" {
		return errors.New("private send journal required; nothing sent")
	}
	if attachmentMode {
		if device.ID == nil {
			return errors.New("pairing required")
		}
		return downloadAttachment(ctx, client, db, os.Args[2], os.Args[3])
	}
	accept := func(jid types.JID, chats map[string]string) string {
		j := jid.ToNonAD().String()
		if chats[j] != "" {
			return j
		}
		if jid.Server == types.HiddenUserServer || jid.Server == types.DefaultUserServer {
			alternate, e := device.GetAltJID(ctx, jid.ToNonAD())
			if e == nil && chats[alternate.String()] != "" {
				return alternate.String()
			}
		}
		return ""
	}
	acceptInfo := func(info types.MessageInfo, chats map[string]string) string {
		j := accept(info.Chat, chats)
		if j == "" && (info.Chat.Server == types.HiddenUserServer || info.Chat.Server == types.DefaultUserServer) {
			alternate := info.SenderAlt
			if info.IsFromMe {
				alternate = info.RecipientAlt
			}
			if !alternate.IsEmpty() {
				j = accept(alternate, chats)
			}
		}
		return j
	}
	var archiveMu sync.Mutex
	stableChat := func(j string, msg *events.Message, chats map[string]string) (string, error) {
		id := msg.Info.ID
		if p := msg.Message.GetProtocolMessage(); p != nil {
			if p.GetType() == waE2E.ProtocolMessage_REVOKE || p.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT {
				id = p.GetKey().GetID()
			}
		}
		return preferExistingAlias(ctx, db, j, id, chats, device.GetAltJID)
	}
	var offline atomic.Bool
	client.AddEventHandlerWithSuccessStatus(func(event any) bool {
		switch v := event.(type) {
		case *events.LoggedOut:
			log.Print("device logged out; pairing required")
			cancel()
		case *events.Connected:
			log.Print("connected")
		case *events.Disconnected:
			offline.Store(false)
			log.Print("disconnected")
		case *events.OfflineSyncCompleted:
			offline.Store(true)
		case *events.Message, *events.HistorySync, *events.UndecryptableMessage:
			if !collect {
				return true
			}
			archiveMu.Lock()
			defer archiveMu.Unlock()
			chats, e := policy()
			if e != nil {
				syncState.processingFailed()
				log.Print("invalid policy")
				return false
			}
			switch m := v.(type) {
			case *events.UndecryptableMessage:
				// View-once and explicitly unavailable/hidden events are not
				// recoverable user messages and must never be requested.
				if m.UnavailableType == events.UnavailableTypeUnknown &&
					m.DecryptFailMode != events.DecryptFailHide {
					if j := acceptInfo(m.Info, chats); j != "" {
						known, lookupErr := preferExistingAlias(ctx, db, j, m.Info.ID, chats, device.GetAltJID)
						if lookupErr != nil {
							syncState.processingFailed()
							known = j
						}
						if err := recordDecryptGap(db, known, m.Info, time.Now()); err != nil {
							syncState.processingFailed()
							// Diagnostic persistence must never suppress the
							// library's decryption retry request.
							log.Print("decrypt diagnostics persistence failed")
						}
					}
				}
			case *events.Message:
				if j := acceptInfo(m.Info, chats); j != "" {
					original := j
					j, e = stableChat(j, m, chats)
					if e == nil {
						e = save(db, m, j, chats[j])
					}
					if e == nil {
						e = resolveDecryptGap(db, original, m.Info.ID)
					}
				}
			case *events.HistorySync:
				received, eligible := 0, 0
				syncState.observeHistory(m, "", nil) // correlated no-history responses
				now := time.Now()
				cutoff := uint64(now.Add(-recentHistoryWindow).Unix())
				for _, conv := range m.Data.GetConversations() {
					received += len(conv.GetMessages())
					jid, err := types.ParseJID(conv.GetID())
					if err != nil {
						continue
					}
					j := accept(jid, chats)
					scope := historyScope(ctx, j, backfillChat, chats, device.GetAltJID)
					if j == "" || !syncState.permitsHistoryConversation(m, scope) {
						continue
					}
					var persisted []types.MessageInfo
					for _, raw := range conv.GetMessages() {
						webMessage := raw.GetMessage()
						if webMessage == nil || webMessage.GetMessageTimestamp() < cutoff || webMessage.GetMessageTimestamp() > uint64(now.Unix()) {
							continue
						}
						eligible++
						msg, err := client.ParseWebMessage(jid, webMessage)
						if err != nil {
							syncState.processingFailed()
							continue
						}
						storeChat, storeErr := stableChat(j, msg, chats)
						if storeErr != nil {
							e = storeErr
							break
						}
						if e = save(db, msg, storeChat, chats[storeChat]); e != nil {
							break
						}
						if e = resolveDecryptGap(db, j, msg.Info.ID); e != nil {
							break
						}
						if syncState.observesChat(m, scope) {
							var found bool
							found, e = syncState.storedRecord(db, storeChat, msg.Info)
							if e != nil {
								break
							}
							if found {
								persisted = append(persisted, msg.Info)
							}
						}
					}
					if e == nil {
						syncState.observeHistory(m, scope, persisted)
					}
					if e != nil {
						break
					}
				}
				log.Printf("history batch %s: %d received, %d in authorized chats within seven days", m.Data.GetSyncType(), received, eligible)
			}
			if e != nil {
				syncState.processingFailed()
				log.Print("message persistence failed")
				return false
			}
		}
		return true
	})
	if device.ID == nil {
		if mode != "pair" && !pairByCode {
			return errors.New("pairing required")
		}
		var phone string
		if pairByCode {
			phone, err = loadPairPhone()
			if err != nil {
				return err
			}
		}
		qr, err := client.GetQRChannel(ctx)
		if err != nil {
			return errors.New("QR unavailable")
		}
		if err = client.ConnectContext(ctx); err != nil {
			return errors.New("connect failed")
		}
		codeIssued := false
		for item := range qr {
			if item.Event == "code" {
				if mode == "pair" {
					qrterminal.GenerateHalfBlock(item.Code, qrterminal.L, os.Stdout)
				} else if !codeIssued {
					pairCtx, stop := context.WithTimeout(ctx, 20*time.Second)
					code, pairErr := client.PairPhone(pairCtx, phone, false, whatsmeow.PairClientChrome, "Chrome (Linux)")
					stop()
					if pairErr != nil || code == "" {
						return errors.New("WhatsApp could not issue a pairing code")
					}
					codeIssued = true
					fmt.Println(code)
				}
			}
			if item.Event == "success" {
				if !client.WaitForConnection(40 * time.Second) {
					return errors.New("pairing stored; initial connection unavailable")
				}
				fmt.Println("Paired")
				if !collect {
					return nil
				}
				fmt.Println("Receiving initial history. Keep this window open for 90 seconds.")
				timer := time.NewTimer(90 * time.Second)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return ctx.Err()
				}
				fmt.Println("Initial history window finished.")
				return nil
			}
		}
		return errors.New("pairing expired")
	}
	if mode == "pair" || pairByCode {
		fmt.Println("Already paired")
		return nil
	}
	if err = client.ConnectContext(ctx); err != nil {
		return errors.New("connect failed")
	}
	if recoveryMode {
		requestCtx, stop := context.WithTimeout(ctx, 150*time.Second)
		defer stop()
		syncState.requestHistory(requestCtx, client, db, "", offline.Load)
		backfill, failures := syncState.snapshot()
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"backfill": backfill, "coverage": "observed_delivery_only", "processing_errors": failures})
	}
	if outboundMode {
		return outbound(ctx, client, db, &archiveMu, outboundRequest, mode == "send-approved", chatsAtStartup, tracker)
	}
	if mode == "directory" {
		if !client.WaitForConnection(30 * time.Second) {
			return errors.New("directory offline")
		}
		groups, err := client.GetJoinedGroups(ctx)
		if err != nil {
			return errors.New("groups unavailable")
		}
		entries := map[string]string{}
		for _, g := range groups {
			entries[g.JID.String()] = g.Name
		}
		// Refresh the linked device's address book before reading contact names.
		agendaCtx, stopAgenda := context.WithTimeout(ctx, 15*time.Second)
		if err := client.FetchAppState(agendaCtx, appstate.WAPatchCriticalUnblockLow, true, false); err != nil {
			log.Print("address book refresh unavailable; using cached names")
		}
		stopAgenda()
		contacts, err := device.Contacts.GetAllContacts(ctx)
		if err != nil {
			return errors.New("contacts unavailable")
		}
		for j, c := range contacts {
			if j.Server != types.DefaultUserServer && j.Server != types.HiddenUserServer {
				continue
			}
			other, _ := device.GetAltJID(ctx, j)
			linked := contacts[other]
			entries[j.String()] = contactName(c, linked)
			if entries[j.String()] == "" && !other.IsEmpty() && other.Server == types.DefaultUserServer {
				entries[j.String()] = "+" + other.User
			}
		}
		return json.NewEncoder(os.Stdout).Encode(entries)
	}
	raw, err := os.ReadFile(setting("BRIDGE_TOKEN_FILE", "/secrets/bridge"))
	token := strings.TrimSpace(string(raw))
	if err != nil || len(token) < 32 {
		return errors.New("bridge secret unavailable")
	}
	srv := http.Server{Addr: setting("BRIDGE_BIND", "127.0.0.1:8091"), Handler: workerAPI(client, db, token, &offline, syncState), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 100 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	historyDone := make(chan struct{})
	go func() {
		defer close(historyDone)
		syncState.requestHistory(ctx, client, db, backfillAnchor, offline.Load)
	}()
	defer func() {
		cancel()
		<-historyDone
	}()
	log.Print("worker interface ready")
	err = srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func contactName(contact, linked types.ContactInfo) string {
	for _, name := range []string{contact.FullName, linked.FullName, contact.FirstName, linked.FirstName,
		contact.PushName, linked.PushName, contact.BusinessName, linked.BusinessName} {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return ""
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
