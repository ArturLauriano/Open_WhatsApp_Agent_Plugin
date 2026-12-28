package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type approvedMessage struct {
	Attachment *approvedAttachment `json:"attachment,omitempty"`
	ApprovalID string              `json:"approval_id"`
	Phone      string              `json:"phone"`
	Text       string              `json:"text"`
	Group      string              `json:"group,omitempty"`
	GroupName  string              `json:"group_name,omitempty"`
}

var approvalIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{15,127}$`)

var exactGroupPattern = regexp.MustCompile(`^[0-9]{5,25}(-[0-9]{5,25})?@g\.us$`)

func validGroupFields(q approvedMessage) bool {
	return q.Phone == "" && exactGroupPattern.MatchString(q.Group) && len(q.GroupName) <= 1024 && strings.TrimSpace(q.GroupName) != "" && !strings.ContainsAny(q.GroupName, "\x00\r\n")
}

func parseApprovedMessage(in io.Reader) (approvedMessage, error) {
	var q approvedMessage
	b, e := io.ReadAll(io.LimitReader(in, 65537))
	if e != nil || len(b) > 65536 || !utf8.Valid(b) {
		return q, errors.New("invalid approved request")
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF ||
		!approvalIDPattern.MatchString(q.ApprovalID) ||
		!(internationalPhone.MatchString(q.Phone) && q.Group == "" && q.GroupName == "" || validGroupFields(q)) ||
		len(q.Text) > 12000 || strings.ContainsRune(q.Text, 0) || (q.Attachment == nil && strings.TrimSpace(q.Text) == "") || !validApprovedAttachment(q.Attachment) {
		return approvedMessage{}, errors.New("expected one approved destination (phone or exact group ID and title) and approved text or attachment")
	}
	return q, nil
}

func exactRecipient(phone string, matches []types.IsOnWhatsAppResponse) (types.JID, error) {
	if len(matches) != 1 || !matches[0].IsIn {
		return types.EmptyJID, errors.New("recipient not uniquely registered; nothing sent")
	}
	m := matches[0]
	pn := m.PhoneNumber.ToNonAD()
	j := m.JID.ToNonAD()
	if pn.IsEmpty() && j.Server == types.DefaultUserServer {
		pn = j
	}
	if pn.Server != types.DefaultUserServer || pn.User != phone || j.User == "" ||
		(j.Server != types.DefaultUserServer && j.Server != types.HiddenUserServer) ||
		(j.Server == types.DefaultUserServer && j.User != phone) {
		return types.EmptyJID, errors.New("recipient does not match the approved phone; nothing sent")
	}
	return pn, nil
}

type outboundReceipt struct {
	Status      string    `json:"status"`
	ApprovalID  string    `json:"approval_id"`
	MessageID   string    `json:"message_id"`
	Fingerprint string    `json:"fingerprint"`
	Timestamp   time.Time `json:"timestamp"`
}

func claimOutbound(dir string, q approvedMessage, id string) (outboundReceipt, error) {
	destination := q.Phone
	if q.Group != "" {
		destination = q.Group + "\x00" + q.GroupName
	}
	sign := sha256.Sum256([]byte(destination + "\x00" + q.Text))
	if a := q.Attachment; a != nil {
		sign = sha256.Sum256([]byte("attachment-v1\x00" + destination + "\x00" + q.Text + "\x00" + a.Mode + "\x00" + a.Name + "\x00" + a.SHA256))
	}
	rec := outboundReceipt{"attempt_reserved_delivery_unknown", q.ApprovalID, id, fmt.Sprintf("%x", sign), time.Now().UTC()}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return rec, errors.New("cannot create private send journal")
	}
	err := reserveApproval(filepath.Join(dir, q.ApprovalID+".json"), rec)
	if errors.Is(err, os.ErrExist) {
		return rec, errors.New("approval already used; do not resend without verifying the previous attempt")
	}
	if err != nil {
		return rec, errors.New("cannot persist the reserved approval; nothing sent")
	}
	return rec, nil
}

func outboundInput(mode string) (approvedMessage, error) {
	var q approvedMessage
	var err error
	switch mode {
	case "send-approved":
		return parseApprovedMessage(os.Stdin)
	case "verify-group":
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 513))
		if err != nil || len(b) > 512 {
			return q, errors.New("invalid exact group ID")
		}
		q.Group = strings.TrimSpace(string(b))
		if !exactGroupPattern.MatchString(q.Group) {
			return q, errors.New("invalid exact group ID")
		}
		return q, nil
	default:
		q.Phone, err = loadPairPhone()
		return q, err
	}
}

func groupDestination(id string, allowed map[string]string) (types.JID, error) {
	if !exactGroupPattern.MatchString(id) || allowed[id] == "" {
		return types.EmptyJID, errors.New("group not in the authorized chat list; nothing sent")
	}
	return types.ParseJID(id)
}

func checkGroup(info *types.GroupInfo, to, ownPN, ownLID types.JID, approvedName string) error {
	if info == nil || info.JID != to || info.Name == "" || info.Suspended {
		return errors.New("cannot verify active exact group; nothing sent")
	}
	if approvedName != "" && info.Name != approvedName {
		return errors.New("group title changed since approval; nothing sent")
	}
	for _, p := range info.Participants {
		for _, id := range []types.JID{p.JID, p.PhoneNumber, p.LID} {
			plain := id.ToNonAD()
			if !plain.IsEmpty() && (plain == ownPN.ToNonAD() || plain == ownLID.ToNonAD()) {
				if info.IsAnnounce && !p.IsAdmin && !p.IsSuperAdmin {
					return errors.New("group only allows admins to post; nothing sent")
				}
				return nil
			}
		}
	}
	return errors.New("linked account membership not verified; nothing sent")
}

// On a confirmed server ACK, archive only under a currently authorized
// destination from the server-verified send route. This does not prove
// recipient delivery or grant authority to archive an unrelated conversation.
func persistAcceptedOutbound(db *sql.DB, route []string, own types.JID, message *waE2E.Message, receipt outboundReceipt, allowed map[string]string) error {
	if receipt.Status != "accepted_by_whatsapp" {
		return nil
	}
	var target string
	for _, j := range route {
		if allowed[j] == "" {
			continue
		}
		if target == "" {
			target = j
		}
		var known bool
		if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM messages WHERE chat_jid=? AND id=?) OR EXISTS(SELECT 1 FROM dot_revisions WHERE chat_jid=? AND id=?)", j, receipt.MessageID, j, receipt.MessageID).Scan(&known); err != nil {
			return err
		}
		if known {
			target = j
			break
		}
	}
	if target == "" {
		return nil
	}
	jid, err := types.ParseJID(target)
	if err != nil {
		return err
	}
	return save(db, &events.Message{Info: types.MessageInfo{
		MessageSource: types.MessageSource{Chat: jid, Sender: own.ToNonAD(), IsFromMe: true},
		ID:            receipt.MessageID, Timestamp: receipt.Timestamp,
	}, Message: message}, target, allowed[target])
}

func outbound(ctx context.Context, client *whatsmeow.Client, db *sql.DB, archiveMu *sync.Mutex, q approvedMessage, send bool, allowed map[string]string, tracker *deliveryTracker) error {
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	if !client.WaitForConnection(30*time.Second) || !client.IsLoggedIn() {
		return errors.New("linked device offline; nothing sent")
	}
	var to types.JID
	var route []string
	var recipients [][]string
	own := jidStrings(client.Store.GetJID(), client.Store.GetLID())
	if q.Group != "" {
		var err error
		to, err = groupDestination(q.Group, allowed)
		if err != nil {
			return err
		}
		info, err := client.GetGroupInfo(ctx, to)
		if err != nil {
			return errors.New("cannot verify group with WhatsApp; nothing sent")
		}
		if err := checkGroup(info, to, client.Store.GetJID(), client.Store.GetLID(), q.GroupName); err != nil {
			return err
		}
		route = jidStrings(to)
		// Record original approved members only; group retries remain disabled.
		for _, member := range info.Participants {
			ids := jidStrings(member.JID, member.PhoneNumber, member.LID)
			if len(ids) == 0 || sameAccount(ids, own) {
				continue
			}
			duplicate := false
			for _, prior := range recipients {
				if sameAccount(prior, ids) {
					duplicate = true
					break
				}
			}
			if !duplicate {
				recipients = append(recipients, ids)
			}
		}
		if !send {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"status": "verified_group", "group": to.String(), "group_name": info.Name, "participant_count": len(info.Participants),
			})
		}
	} else {
		found, err := client.IsOnWhatsApp(ctx, []string{"+" + q.Phone})
		if err != nil {
			return errors.New("cannot verify recipient; nothing sent")
		}
		to, err = exactRecipient(q.Phone, found)
		if err != nil {
			return err
		}
		if send {
			// The pinned library may translate a PN into an LID before sending.
			// Capture only the server-verified pair returned by IsOnWhatsApp or
			// GetUserInfo and persist it with this approval, not a caller alias.
			lid := found[0].JID.ToNonAD()
			if lid.Server != types.HiddenUserServer {
				lid, err = client.Store.GetAltJID(ctx, to)
				if err != nil || lid.IsEmpty() {
					info, lookupErr := client.GetUserInfo(ctx, []types.JID{to})
					if lookupErr == nil {
						lid = info[to].LID
					}
				}
			}
			if lid.Server != types.HiddenUserServer {
				lid = types.EmptyJID
			}
			route = jidStrings(to, lid)
			recipients = [][]string{route}
		}
		if !send {
			result := map[string]string{"status": "registered_exact_match"}
			if found[0].VerifiedName != nil && found[0].VerifiedName.Details.GetVerifiedName() != "" {
				result["verified_name"] = found[0].VerifiedName.Details.GetVerifiedName()
			}
			return json.NewEncoder(os.Stdout).Encode(result)
		}
	}

	media, err := readApprovedAttachment(os.Getenv("WDM_ON_DEMAND_ROOT"), q.Attachment)
	if err != nil {
		return err
	}
	dir := os.Getenv("WDM_OUTBOUND_JOURNAL")
	if dir == "" || !filepath.IsAbs(dir) {
		return errors.New("private send journal required; nothing sent")
	}
	rec, err := claimOutbound(dir, q, string(client.GenerateMessageID()))
	if err != nil {
		return err
	}
	message := &waE2E.Message{Conversation: proto.String(q.Text)}
	if media != nil {
		message, err = media.upload(ctx, client, q.Text)
		if err != nil {
			return err
		}
	}
	if tracker == nil {
		return errors.New("private delivery tracker required; nothing sent")
	}
	retry := retryRecord{ApprovalID: rec.ApprovalID, MessageID: rec.MessageID, Chat: route, Own: own, Recipients: recipients, Group: q.Group != ""}
	if !retry.Group && !to.IsBot() {
		// SendMessage can add a reporting-token secret. Generate it beforehand
		// when that feature is enabled, so the encrypted capsule contains the
		// exact original protobuf, even if the process exits before server ACK.
		if client.SendReportingTokens && message.GetMessageContextInfo().GetMessageSecret() == nil {
			if message.MessageContextInfo == nil {
				message.MessageContextInfo = &waE2E.MessageContextInfo{}
			}
			secret := make([]byte, 32)
			if _, err := rand.Read(secret); err != nil {
				return errors.New("message preparation failed; nothing sent")
			}
			message.MessageContextInfo.MessageSecret = secret
		}
		retry.Payload, err = proto.Marshal(message)
		if err != nil {
			return errors.New("cannot prepare protected retry payload; nothing sent")
		}
	}
	if err := tracker.register(&retry); err != nil {
		return errors.New("cannot persist protected delivery state; nothing sent")
	}
	response, err := client.SendMessage(ctx, to, message,
		whatsmeow.SendRequestExtra{ID: types.MessageID(rec.MessageID), Timeout: 25 * time.Second})
	if err != nil {
		return errors.New("delivery unknown; do not resend automatically; check the conversation first")
	}
	rec.Status = "accepted_by_whatsapp"
	if !response.Timestamp.IsZero() {
		rec.Timestamp = response.Timestamp.UTC()
	}
	// Never overwrite the one-use marker; even a crash preserves duplicate protection.
	f, err := os.OpenFile(filepath.Join(dir, q.ApprovalID+".accepted.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("WhatsApp accepted the message but receipt could not be saved; do not resend")
	}
	err = json.NewEncoder(f).Encode(rec)
	if err == nil {
		err = f.Sync()
	}
	cerr := f.Close()
	if err != nil || cerr != nil {
		return errors.New("WhatsApp accepted the message but receipt could not be saved; do not resend")
	}
	archiveMu.Lock()
	// Capture server-accepted outgoing content in the ordinary scoped
	// message store even when the device does not echo it. Failure here
	// must never change the already-accepted send into a retryable send.
	if current, policyErr := policy(); policyErr == nil {
		if persistErr := persistAcceptedOutbound(db, route, client.Store.GetJID(), message, rec, current); persistErr != nil {
			log.Print("accepted outbound message archive failed; do not resend")
		}
	} else {
		log.Print("accepted outbound message archive policy unavailable; do not resend")
	}
	archiveMu.Unlock()
	// The bounded observation window can pick up immediate recipient or own-
	// device protocol retries. Later connection cycles also process receipts.
	// Server ACK is already durable: no waiting timeout can trigger a new send.
	timer := time.NewTimer(receiptWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	if err := outputOutboundStatus(dir, rec.ApprovalID); err != nil {
		log.Print("WhatsApp accepted the message but delivery status could not be read; do not resend")
		// ACK is already durable; report acceptance independently of the
		// optional delivery snapshot rather than returning a retryable failure.
		return json.NewEncoder(os.Stdout).Encode(struct {
			outboundReceipt
			Delivery deliveryStatus `json:"delivery"`
		}{rec, deliveryStatus{MessageID: rec.MessageID, DeliveryState: "unknown"}})
	}
	return nil
}
