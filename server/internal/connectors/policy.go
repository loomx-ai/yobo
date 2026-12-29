package connectors

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"regexp"
	"slices"
	"strings"
)

func IsWrite(action string) bool {
	if genericAction.MatchString(action) {
		return strings.HasPrefix(action, "call.")
	}
	return IsDelivery(action) || slices.Contains([]string{"mail_mark_read", "mail_mark_unread", "mail_move_message", "mail_delete_message"}, action)
}
func IsDelivery(action string) bool {
	return slices.Contains([]string{"mail_send_message", "mail_reply_message", "mail_forward_message"}, action)
}

var connectorAppID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,99}$`)
var genericAction = regexp.MustCompile(`^(read|call)\.[a-z0-9][a-z0-9_-]{0,99}\.[a-zA-Z0-9_.-]{1,160}$`)

func ValidApp(id string) bool { return connectorAppID.MatchString(id) }
func BuiltIn(id string) bool  { return slices.Contains([]string{"gmail", "126", "163"}, id) }
func Allows(conn Connection, action string) bool {
	if genericAction.MatchString(action) {
		return conn.Actions != nil && slices.Contains(conn.Actions, action) && strings.SplitN(action, ".", 3)[1] == conn.AppID
	}
	return BuiltIn(conn.AppID) && slices.Contains(Actions(conn.AppID), action)
}

func NormalizeAddress(value string) (string, error) {
	if strings.ContainsAny(value, "\r\n,;<>\x00") {
		return "", errors.New("Exactly one plain email address is required")
	}
	a, err := mail.ParseAddress(value)
	if err != nil || a.Name != "" || a.Address != value || !strings.Contains(value, "@") {
		return "", errors.New("Exactly one plain email address is required")
	}
	return strings.ToLower(a.Address), nil
}
func ValidateGrant(conn Connection, p ConnectionGrantInput) error {
	if len(p.Actions) > 128 || len(p.Resources) > 100 || len(p.Recipients) > 20 {
		return errors.New("Permission selection is too large")
	}
	for _, a := range p.Actions {
		if !Allows(conn, a) {
			return errors.New("Unknown connector action")
		}
		if conn.Actions != nil && !slices.Contains(conn.Actions, a) {
			return errors.New("This tool is disabled for the account")
		}
		if !IsWrite(a) && !conn.CanRead {
			return errors.New("Account does not have read access")
		}
		if IsWrite(a) && !conn.CanSend {
			return errors.New("Account does not have write access")
		}
		if (a == "mail_reply_message" || a == "mail_forward_message") && !slices.Contains(p.Actions, "mail_read_message") {
			return errors.New("Reply also requires reading the original message")
		}
	}
	for _, v := range p.Resources {
		if v == "" || len(v) > 512 {
			return errors.New("Invalid resource")
		}
	}
	for _, v := range p.Recipients {
		a, e := NormalizeAddress(v)
		if e != nil || a != v {
			return errors.New("Use lowercase, explicit recipient addresses")
		}
	}
	for _, a := range p.Actions {
		if !genericAction.MatchString(a) && a != "mail_send_message" {
			if len(p.Resources) == 0 {
				return errors.New("Select at least one resource")
			}
		}
		if IsDelivery(a) && len(p.Recipients) == 0 {
			return errors.New("Select allowed recipients")
		}
	}
	return nil
}

func ToolName(app, action string) string {
	if genericAction.MatchString(action) {
		parts := strings.SplitN(action, ".", 3)
		name := strings.NewReplacer(".", "_", "-", "_").Replace("app_" + parts[1] + "_" + parts[2])
		if len(name) > 52 {
			name = name[:52]
		}
		return name + "_" + fmt.Sprintf("%x", sha256.Sum256([]byte(action)))[:10]
	}
	return "app_" + app + "_" + strings.TrimPrefix(action, "mail_")
}

func ParsePayload(raw json.RawMessage) (ConnectorPayload, error) {
	var p ConnectorPayload
	if len(raw) > 128<<10 {
		return p, errors.New("Connector arguments are too large")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, errors.New("Unsupported connector arguments")
	}
	if dec.Decode(new(any)) != io.EOF {
		return p, errors.New("Invalid connector arguments")
	}
	if p.SourceDigest != "" || p.RequestDigest != "" || p.RemoteDigest != "" || p.RemoteBaseline != "" {
		return p, errors.New("Unsupported connector arguments")
	}
	for _, a := range p.Attachments {
		if a.RemoteFileID != "" || a.FileID == "" || a.Name != "" || a.ContentType != "" || a.Size != 0 || a.Checksum != "" || len(a.Data) > 0 {
			return p, errors.New("Unsupported connector arguments")
		}
	}
	return p, nil
}

var mailActions = []string{"mail_search", "mail_read_message", "mail_send_message", "mail_reply_message"}
var neteaseActions = append(append([]string{}, mailActions...), "mail_list_folders", "mail_folder_status", "mail_download_attachment", "mail_mark_read", "mail_mark_unread", "mail_move_message", "mail_delete_message", "mail_forward_message")

func Actions(app string) []string {
	if app == "126" || app == "163" {
		return neteaseActions
	}
	if app == "gmail" {
		return mailActions
	}
	return nil
}

func IsGenericAction(action string) bool { return genericAction.MatchString(action) }

func ValidateBoundAction(conn Connection, grant *ConnectionGrant, b WorkBinding, action string, p ConnectorPayload) error {
	if grant == nil || grant.Revision != b.GrantRevision || grant.BotID != b.BotID || grant.ConnectionID != conn.ID || (grant.WorkItemID != "" && grant.WorkItemID != b.WorkItemID) || !slices.Contains(b.Actions, action) || !slices.Contains(grant.Actions, action) || !Allows(conn, action) {
		return errors.New("Action is outside this Bot's permission")
	}
	if !IsWrite(action) && !conn.CanRead || IsWrite(action) && !conn.CanSend {
		return errors.New("Upstream account permission is insufficient")
	}
	if conn.Actions != nil && !slices.Contains(conn.Actions, action) {
		return errors.New("This tool is disabled for the account")
	}
	if !IsGenericAction(action) && action != "mail_send_message" && action != "mail_list_folders" && (!slices.Contains(b.Resources, p.Resource) || !slices.Contains(grant.Resources, p.Resource)) {
		return errors.New("Resource is outside this work's permission")
	}
	if action == "mail_move_message" && (!slices.Contains(b.Resources, p.TargetFolder) || !slices.Contains(grant.Resources, p.TargetFolder)) {
		return errors.New("Resource is outside this work's permission")
	}
	if IsDelivery(action) {
		for _, recipient := range MailRecipients(p) {
			if !slices.Contains(b.Recipients, recipient) || !slices.Contains(grant.Recipients, recipient) {
				return errors.New("Recipient is outside this work's permission")
			}
		}
		if (action == "mail_reply_message" || action == "mail_forward_message") && (!slices.Contains(b.Actions, "mail_read_message") || !slices.Contains(grant.Actions, "mail_read_message")) {
			return errors.New("Reply requires reading the original message")
		}
	}
	return nil
}
