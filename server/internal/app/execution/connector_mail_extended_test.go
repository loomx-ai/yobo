package execution

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yobo/server/internal/connectors"
)

func neteaseWorkFixture(t *testing.T) (*Service, Run, *connectorBackendFixture) {
	a, r, p := connectorFixture(t)
	p.providers["126"] = p
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		c := st.Connection("account-a")
		c.AppID = "126"
		c.Subject = "work@126.com"
		st.AppInstalls = append(st.AppInstalls, connectors.AppInstall{ID: "126", Enabled: true, Revision: 1})
		for i := range st.ConnectionGrants {
			st.ConnectionGrants[i].Actions = connectors.Actions("163")
			st.ConnectionGrants[i].Resources = []string{"INBOX", "Archive"}
		}
		for i := range st.WorkBindings {
			st.WorkBindings[i].Actions = connectors.Actions("163")
			st.WorkBindings[i].Resources = []string{"INBOX", "Archive"}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return a, r, p
}
func TestExtendedMailboxWritesUseOneApprovalAndNoReplay(t *testing.T) {
	for _, action := range []string{"mail_mark_read", "mail_mark_unread", "mail_move_message", "mail_delete_message", "mail_forward_message"} {
		t.Run(action, func(t *testing.T) {
			a, r, p := neteaseWorkFixture(t)
			input := connectors.ConnectorPayload{Resource: "INBOX", MessageID: "message"}
			if action == "mail_move_message" {
				input.TargetFolder = "Archive"
			}
			if action == "mail_forward_message" {
				input.MessageID = ""
				input.ReplyTo = "message"
				input.To = "release@example.org"
				input.Subject = "Forward"
				input.Body = "Review"
			}
			raw := json.RawMessage(marshal(input))
			name := connectors.ToolName("126", action)
			result, err := a.connectors.Call(context.Background(), r, name, raw)
			if err != nil || !strings.Contains(result, "awaiting_approval") {
				t.Fatal(result, err)
			}
			if _, err = a.connectors.Call(context.Background(), r, name, raw); err != nil {
				t.Fatal(err)
			}
			st, _ := a.store.Snapshot()
			if len(st.ConnectorIntents) != 1 {
				t.Fatal("duplicate intent")
			}
			intent := st.ConnectorIntents[0]
			ap := st.Approval(intent.ApprovalID)
			if p.sent.Load() != 0 {
				t.Fatal("write before approval")
			}
			if err = a.Resolve(ap.ID, ap.Digest, "approved"); err != nil {
				t.Fatal(err)
			}
			a.connectors.Tick()
			if p.sent.Load() != 0 {
				t.Fatal("write before handoff")
			}
			handoff(t, a, r)
			a.connectors.Tick()
			a.connectors.Tick()
			if p.sent.Load() != 1 {
				t.Fatal("write duplicated")
			}
		})
	}
}
func TestExpandedMailPermissionsCoverDestinationAndAllRecipients(t *testing.T) {
	a, r, _ := neteaseWorkFixture(t)
	st, _ := a.store.Snapshot()
	b := st.WorkBindings[0]
	for _, input := range []connectors.ConnectorPayload{{Resource: "INBOX", TargetFolder: "Outside"}, {Resource: "INBOX", To: "release@example.org", BCC: []string{"foreign@example.org"}}} {
		action := "mail_move_message"
		if input.To != "" {
			action = "mail_send_message"
		}
		if err := connectors.ValidateBoundAction(*st.Connection("account-a"), &st.ConnectionGrants[0], b, action, input); err == nil {
			t.Fatal("permission escape accepted", action)
		}
	}
	c := *st.Connection("account-a")
	if err := connectors.ValidateGrant(c, connectors.ConnectionGrantInput{Actions: []string{"mail_mark_read"}, Resources: []string{"INBOX"}}); err != nil {
		t.Fatal("mailbox writes incorrectly require recipients", err)
	}
	specs := a.connectors.ToolsFor(r)
	if len(specs) != 13 {
		t.Fatalf("expected 12 mail tools and access request, got %d", len(specs))
	}
}
func TestFrozenMailAttachmentsStayPrivateAndRejectOtherConversations(t *testing.T) {
	a, r, provider := neteaseWorkFixture(t)
	vault := provider.vault
	data := []byte("PRIVATE_ATTACHMENT_BYTES")
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	file := StoredFile{File: File{ID: "attachment", ConversationID: r.ConversationID, Name: "report.txt", Size: int64(len(data)), Checksum: hash(string(data))}, LocalPath: path}
	if err := a.store.Update("fixture", "", "", func(st *State) error { st.Files = append(st.Files, file); return nil }); err != nil {
		t.Fatal(err)
	}
	input := connectors.ConnectorPayload{To: "release@example.org", Subject: "Report", Body: "body", Attachments: []connectors.ConnectorMailAttachment{{FileID: file.ID}}}
	foreign := r
	foreign.ConversationID = "other"
	if _, err := a.connectors.Call(context.Background(), foreign, "app_126_send_message", json.RawMessage(marshal(input))); err == nil {
		t.Fatal("foreign conversation file accepted")
	}
	if _, err := a.connectors.Call(context.Background(), r, "app_126_send_message", json.RawMessage(marshal(input))); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	intent := st.ConnectorIntents[0]
	frozen, err := connectors.OpenPayload(vault, intent)
	if err != nil || !bytes.Equal(frozen.Attachments[0].Data, data) {
		t.Fatal(err)
	}
	preview, err := a.connectors.Preview(intent.ID)
	if err != nil || len(preview.Payload.Attachments[0].Data) != 0 || strings.Contains(marshal(preview), "UFJJVkFURV9BVFRBQ0hNRU5UX0JZVEVT") {
		t.Fatal("preview exposed file bytes", err)
	}
	if err = os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(frozen.Attachments[0].Data, data) {
		t.Fatal("frozen bytes changed")
	}
}
func TestDownloadedMailAttachmentIsPublishedInsideWorkdir(t *testing.T) {
	a, r, provider := neteaseWorkFixture(t)
	a.dataDir = t.TempDir()
	if err := os.Mkdir(filepath.Join(a.dataDir, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	provider.readResult = json.RawMessage(marshal(connectors.DownloadedMailAttachment{Name: "../../outside.txt", ContentType: "text/plain", Data: []byte("download")}))
	result, err := a.connectors.Call(context.Background(), r, "app_126_download_attachment", json.RawMessage(`{"resource":"INBOX","messageId":"m","attachmentId":"a"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		File File   `json:"file"`
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(result), &out) != nil || out.File.Name != "outside.txt" || strings.Contains(out.Path, "..") {
		t.Fatal(result)
	}
	file, err := a.File(out.File.ID)
	if err != nil || file.ConversationID != r.ConversationID || file.Checksum != hash("download") {
		t.Fatal(file, err)
	}
}
