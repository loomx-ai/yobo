package devicesync

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/app/execution"
	"yobo/server/internal/connectors"
	"yobo/server/internal/secrets"
	"yobo/server/internal/secrets/secretstest"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

func testFileApproval(runID, digest string) state.Approval {
	return state.Approval{ID: "approval", RunID: runID, Tool: "write_file", Digest: digest, Baseline: "missing",
		Arguments: json.RawMessage(`{"path":"approval-note.txt","content":"Approved text"}`),
		Status:    "pending", Created: state.Now(), Expires: time.Now().Add(time.Hour).Format(time.RFC3339Nano)}
}

func TestSignedApprovalOfNativeArgumentsRequiresHostReview(t *testing.T) {
	f, device := newFixture(t), newTestDevice()
	f.addDevice(t, device, []string{state.SyncView, state.SyncApprove})
	approval := testFileApproval("run", "frozen")
	approval.Tool, approval.Baseline = "item/fileChange/requestApproval", ""
	approval.Arguments = json.RawMessage(`{"itemId":"native-item","callback":"private-callback"}`)
	if err := f.store.Update("test.native_approval", "talk", "run", func(st *state.State) error {
		st.Runs = append(st.Runs, state.Run{ID: "run", BotID: "bot", ConversationID: "talk", Workdir: f.dir, Status: "waiting_approval"})
		st.Approvals = append(st.Approvals, approval)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, body any) *httptest.ResponseRecorder {
		return call(f.remote, device.request(method, "/sync/v1"+path, f.environment, body))
	}
	preview := request("GET", "/approvals/approval", nil)
	wantStatus(t, preview, 200)
	data := parseResponse[map[string]any](t, preview)
	if data["digest"] != approval.Digest || data["canApprove"] == true || data["details"] != nil ||
		strings.Contains(preview.Body.String(), "private-callback") {
		t.Fatalf("unsafe native approval preview: %s", preview.Body)
	}
	decide := func(decision string) *httptest.ResponseRecorder {
		cmd := envelope(t, f, "approval.decide", approval.ID, map[string]string{"digest": approval.Digest, "decision": decision})
		return request("POST", "/commands", cmd)
	}
	wantStatus(t, decide("approved"), 403)
	st, _ := f.store.Snapshot()
	if st.Approval(approval.ID).Status != "pending" || st.Run(approval.RunID).Status != "waiting_approval" || len(st.Sync.Receipts) != 0 {
		t.Fatal("remote approval changed the native operation")
	}
	wantStatus(t, decide("deferred"), 200)
	wantStatus(t, decide("approved"), 403)
	if err := f.host.exec.(*execution.Service).Resolve(approval.ID, approval.Digest, "approved"); err != nil {
		t.Fatal(err)
	}
	st, _ = f.store.Snapshot()
	if st.Approval(approval.ID).Status != "approved" || st.Run(approval.RunID).Status != "running" || len(st.Sync.Receipts) != 1 {
		t.Fatal("host approval did not resume the Run after remote deferral")
	}
}

func TestSignedApprovalPreviewShowsOnlyFieldsForTheMailAction(t *testing.T) {
	f := newFixture(t)
	approver, viewer := newTestDevice(), newTestDevice()
	f.addDevice(t, approver, []string{state.SyncView, state.SyncApprove})
	f.addDevice(t, viewer, []string{state.SyncView})
	vault := &secrets.Vault{Store: secretstest.NewStore()}
	f.host.Connections, _ = f.host.exec.(*execution.Service).Connect(vault, nil)
	tests := []struct {
		action  string
		input   json.RawMessage
		details map[string]any
	}{
		{action: "mail_mark_read", details: map[string]any{"Source folder": "inbox", "Message": "message-42"}},
		{action: "mail_mark_unread", details: map[string]any{"Source folder": "inbox", "Message": "message-42"}},
		{action: "mail_delete_message", details: map[string]any{"Source folder": "inbox", "Message": "message-42"}},
		{action: "mail_move_message", details: map[string]any{"Source folder": "inbox", "Message": "message-42", "Destination folder": "archive"}},
		{action: "mail_forward_message", details: map[string]any{"Source folder": "inbox", "To": "recipient@example.test", "Subject": "Forwarded mail",
			"Body": "Plain body", "HTML source": "<p>Full HTML body</p>", "CC": []any{"cc@example.test"}, "BCC": []any{"bcc@example.test"},
			"Attachments": []any{"mail.txt"}, "Reply to": "original-42", "Reply all": true}},
		{action: "call.example.write", input: json.RawMessage(`{"token":"private-input"}`)},
		{action: "mail_send_message", input: json.RawMessage(`{"token":"private-input"}`)},
	}
	if err := f.store.Update("test.approval_previews", "talk", "run", func(st *state.State) error {
		st.Runs = append(st.Runs, state.Run{ID: "run", BotID: "bot", ConversationID: "talk", WorkItemID: "work", Role: "worker", Status: "waiting_approval"})
		st.WorkItems = append(st.WorkItems, work.WorkItem{ID: "work", BotID: "bot", ConversationID: "talk", ActiveRunID: "run", Status: "waiting_approval"})
		st.Connections = append(st.Connections, connectors.Connection{ID: "mail", AppID: "163", Alias: "Work", Subject: "sender@example.test", Status: "active", Revision: 1, CanSend: true})
		st.SetInstalled("163", true)
		actions := connectors.Actions("163")
		folders := []string{"inbox", "archive"}
		recipients := []string{"recipient@example.test", "cc@example.test", "bcc@example.test"}
		st.ConnectionGrants = append(st.ConnectionGrants, connectors.ConnectionGrant{ID: "mail-grant", WorkItemID: "work", BotID: "bot", ConnectionID: "mail",
			Revision: 1, Actions: actions, Resources: folders, Recipients: recipients})
		st.WorkBindings = append(st.WorkBindings, connectors.WorkBinding{ID: "mail-binding", WorkItemID: "work", BotID: "bot", ConnectionID: "mail",
			GrantID: "mail-grant", GrantRevision: 1, ConnectionRevision: 1, Actions: actions, Resources: folders, Recipients: recipients})
		for _, item := range tests {
			id := strings.ReplaceAll(item.action, ".", "_")
			sealed, err := connectors.SealPayload(vault, id, connectors.ConnectorPayload{
				Input: item.input, Resource: "inbox", MessageID: "message-42", TargetFolder: "archive", ReplyTo: "original-42",
				To: "recipient@example.test", Subject: "Forwarded mail", Body: "Plain body", HTML: "<p>Full HTML body</p>", ReplyAll: true,
				CC: []string{"cc@example.test"}, BCC: []string{"bcc@example.test"}, SourceDigest: "private-digest",
				Attachments: []connectors.ConnectorMailAttachment{{Name: "mail.txt", RemoteFileID: "private-file", Data: []byte("private-bytes")}},
			})
			if err != nil {
				return err
			}
			st.ConnectorIntents = append(st.ConnectorIntents, connectors.ConnectorIntent{
				ID: id, ApprovalID: id, WorkItemID: "work", OriginRunID: "run", BotID: "bot", ConnectionID: "mail", BindingID: "mail-binding",
				ConnectionRevision: 1, Action: item.action, Version: connectors.ActionVersion, PayloadDigest: "private-payload-digest",
				Baseline: "private-baseline", SealedPayload: sealed, Status: "awaiting_approval", Expires: time.Now().Add(time.Hour).Format(time.RFC3339Nano),
			})
			st.Approvals = append(st.Approvals, state.Approval{ID: id, IntentID: id, RunID: "run",
				Tool: item.action, Digest: "frozen", Status: "pending"})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	decide := func(device testDevice, target, decision string) *httptest.ResponseRecorder {
		cmd := envelope(t, f, "approval.decide", target, map[string]string{"digest": "frozen", "decision": decision})
		return call(f.remote, device.request("POST", "/sync/v1/commands", f.environment, cmd))
	}
	for _, item := range tests {
		t.Run(item.action, func(t *testing.T) {
			id := strings.ReplaceAll(item.action, ".", "_")
			path := "/sync/v1/approvals/" + id
			wantStatus(t, call(f.remote, viewer.request("GET", path, f.environment, nil)), 403)
			res := call(f.remote, approver.request("GET", path, f.environment, nil))
			wantStatus(t, res, 200)
			var preview struct {
				CanApprove bool           `json:"canApprove"`
				Details    map[string]any `json:"details"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &preview); err != nil {
				t.Fatal(err)
			}
			if item.details != nil {
				item.details["Account"], item.details["Action"] = "Work · sender@example.test", item.action
			}
			if preview.CanApprove != (item.details != nil) || !reflect.DeepEqual(preview.Details, item.details) {
				t.Fatalf("unexpected approval preview %s", res.Body)
			}
			if item.details == nil {
				wantStatus(t, decide(approver, id, "approved"), 403)
			}
		})
	}
	if err := f.store.Update("test.mail_handoff", "talk", "run", func(st *state.State) error {
		st.Run("run").SetState("completed", "connector_handoff", "", nil)
		st.WorkItem("work").ConnectorPending = "mail_forward_message"
		st.Intent("mail_forward_message").Handoff = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, decide(viewer, "mail_forward_message", "approved"), 403)
	wantStatus(t, decide(approver, "mail_forward_message", "approved"), 200)
	if err := f.store.Update("test.mail_grant_changed", "", "", func(st *state.State) error {
		st.ConnectionGrants[0].Revision++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, decide(approver, "mail_move_message", "approved"), 403)
	res := call(f.remote, approver.request("GET", "/sync/v1/approvals/mail_move_message", f.environment, nil))
	wantStatus(t, res, 200)
	if strings.Contains(res.Body.String(), `"details"`) || strings.Contains(res.Body.String(), `"canApprove":true`) {
		t.Fatalf("revoked binding still exposes approval details: %s", res.Body)
	}
	wantStatus(t, decide(approver, "mail_move_message", "rejected"), 200)
	st, _ := f.store.Snapshot()
	if len(st.Sync.Receipts) != 2 || st.Intent("mail_forward_message").ApprovedBy.DeviceID != approver.id || st.Intent("mail_move_message").Status != "rejected" {
		t.Fatal("only authorized approval and rejection should be recorded")
	}
}

func TestSignedApprovalPreviewShowsAuthorizedWorkspaceFileChanges(t *testing.T) {
	f := newFixture(t)
	approver, filesApprover, viewer := newTestDevice(), newTestDevice(), newTestDevice()
	f.addDevice(t, approver, []string{state.SyncView, state.SyncApprove})
	f.addDevice(t, filesApprover, []string{state.SyncView, state.SyncApprove, state.SyncFiles})
	f.addDevice(t, viewer, []string{state.SyncView, state.SyncFiles})
	const before = "original line\n"
	const after = "<p>proposed line</p>\n"
	for name, content := range map[string]string{"shared.txt": before, "private.txt": before, "stale.txt": "file changed\n"} {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	baseline := digest([]byte(before))
	if err := f.store.Update("test.workspace_approval_previews", "talk", "run", func(st *state.State) error {
		st.Runs = append(st.Runs,
			state.Run{ID: "run", BotID: "bot", ConversationID: "talk", Workdir: f.dir, Status: "waiting_approval"},
			state.Run{ID: "private-run", BotID: "bot", ConversationID: "secret", Workdir: f.dir, Status: "waiting_approval"},
		)
		for _, file := range []workspace.File{
			{ID: "shared", ConversationID: "talk", Name: "shared.txt", Size: int64(len(before)), Checksum: baseline},
			{ID: "private", ConversationID: "secret", Name: "private.txt", Size: int64(len(before)), Checksum: baseline},
			{ID: "stale", ConversationID: "talk", Name: "stale.txt", Size: int64(len(before)), Checksum: baseline},
		} {
			st.Files = append(st.Files, state.StoredFile{File: file})
		}
		for _, item := range []struct{ id, path, content, baseline string }{
			{"create", "notes/new.txt", after, "missing"},
			{"empty", "empty.txt", "", "missing"},
			{"replace", "shared.txt", after, baseline},
			{"private", "private.txt", after, baseline},
			{"stale", "stale.txt", after, baseline},
			{"taken", "private.txt", after, "missing"},
			{"absolute", filepath.Join(f.dir, "hidden.txt"), after, "missing"},
			{"escape", "../hidden.txt", after, "missing"},
			{"oversize", "large.txt", strings.Repeat("x", (64<<10)+1), "missing"},
			{"native", "native.txt", after, ""},
			{"private-run", "hidden.txt", after, "missing"},
		} {
			args, err := json.Marshal(map[string]string{"path": item.path, "content": item.content, "token": "private-token"})
			if err != nil {
				return err
			}
			runID := "run"
			if item.id == "private-run" {
				runID = item.id
			}
			st.Approvals = append(st.Approvals, state.Approval{ID: item.id, RunID: runID, Tool: "write_file",
				Arguments: args, Baseline: item.baseline, Digest: digest(args), Status: "pending", Expires: time.Now().Add(time.Hour).Format(time.RFC3339Nano)})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, call(f.remote, viewer.request("GET", "/sync/v1/approvals/replace", f.environment, nil)), 403)
	for _, item := range []struct {
		name, id   string
		device     testDevice
		canApprove bool
		details    map[string]string
	}{
		{"create", "create", approver, true, map[string]string{"Action": "Create file", "File path": "notes/new.txt", "After": after}},
		{"empty", "empty", approver, true, map[string]string{"Action": "Create file", "File path": "empty.txt", "After": ""}},
		{"replace", "replace", filesApprover, true, map[string]string{"Action": "Replace file", "File path": "shared.txt", "Before": before, "After": after}},
		{"no file grant", "replace", approver, false, map[string]string{"Action": "Replace file", "File path": "shared.txt"}},
		{"private baseline", "private", filesApprover, false, map[string]string{"Action": "Replace file", "File path": "private.txt"}},
		{"changed baseline", "stale", filesApprover, false, map[string]string{"Action": "Replace file", "File path": "stale.txt"}},
		{"file appeared", "taken", filesApprover, false, map[string]string{"Action": "Create file", "File path": "private.txt"}},
		{"absolute path", "absolute", filesApprover, false, nil},
		{"traversal", "escape", filesApprover, false, nil},
		{"oversize", "oversize", approver, false, map[string]string{"Action": "Create file", "File path": "large.txt"}},
		{"unstructured native request", "native", filesApprover, false, nil},
		{"conversation out of scope", "private-run", filesApprover, false, nil},
	} {
		t.Run(item.name, func(t *testing.T) {
			res := call(f.remote, item.device.request("GET", "/sync/v1/approvals/"+item.id, f.environment, nil))
			wantStatus(t, res, 200)
			preview := parseResponse[struct {
				CanApprove bool              `json:"canApprove"`
				Digest     string            `json:"digest"`
				Details    map[string]string `json:"details"`
			}](t, res)
			if preview.CanApprove != item.canApprove || !reflect.DeepEqual(preview.Details, item.details) {
				t.Fatalf("unexpected approval preview %s", res.Body)
			}
			if !item.canApprove {
				cmd := envelope(t, f, "approval.decide", item.id, map[string]string{"decision": "approved", "digest": preview.Digest})
				wantStatus(t, call(f.remote, item.device.request("POST", "/sync/v1/commands", f.environment, cmd)), 403)
			}
		})
	}
	previewReplace := call(f.remote, filesApprover.request("GET", "/sync/v1/approvals/replace", f.environment, nil))
	wantStatus(t, previewReplace, 200)
	replaceDigest := parseResponse[struct{ Digest string }](t, previewReplace).Digest
	if err := os.WriteFile(filepath.Join(f.dir, "shared.txt"), []byte("changed after review\n"), 0600); err != nil {
		t.Fatal(err)
	}
	replace := envelope(t, f, "approval.decide", "replace", map[string]string{"decision": "approved", "digest": replaceDigest})
	wantStatus(t, call(f.remote, filesApprover.request("POST", "/sync/v1/commands", f.environment, replace)), 403)
	res := call(f.remote, approver.request("GET", "/sync/v1/approvals/create", f.environment, nil))
	wantStatus(t, res, 200)
	digest := parseResponse[struct{ Digest string }](t, res).Digest
	cmd := envelope(t, f, "approval.decide", "create", map[string]string{"decision": "approved", "digest": digest})
	wantStatus(t, call(f.remote, approver.request("POST", "/sync/v1/commands", f.environment, cmd)), 200)
	st, _ := f.store.Snapshot()
	if st.Approval("create").Status != "approved" || st.Approval("replace").Status != "pending" || len(st.Sync.Receipts) != 1 {
		t.Fatal("the reviewed operation and its receipt were not committed")
	}
	res = call(f.remote, filesApprover.request("GET", "/sync/v1/conversations/talk", f.environment, nil))
	wantStatus(t, res, 200)
	for _, private := range []string{"proposed line", "original line", "private-token", f.dir} {
		if strings.Contains(res.Body.String(), private) {
			t.Fatalf("detail included private approval field %q", private)
		}
	}
}

func TestSignedApprovalPreviewsAndGuardsGitHubIssues(t *testing.T) {
	f := newFixture(t)
	approver, second, viewer := newTestDevice(), newTestDevice(), newTestDevice()
	f.addDevice(t, approver, []string{state.SyncView, state.SyncApprove})
	f.addDevice(t, second, []string{state.SyncView, state.SyncApprove})
	f.addDevice(t, viewer, []string{state.SyncView})
	vault := &secrets.Vault{Store: secretstest.NewStore()}
	f.host.Connections, _ = f.host.exec.(*execution.Service).Connect(vault, nil)
	request := func(device testDevice, method, path string, value any) *httptest.ResponseRecorder {
		return call(f.remote, device.request(method, path, f.environment, value))
	}
	const args = `{"owner":"octo","repo":"demo","title":"Fix issue","body":"first line\n<script>body</script>","labels":["bug"],"assignees":["octocat"],"milestone":3}`
	const comment = `{"owner":"octo","repo":"demo","issueNumber":27,"body":"first line\n<script>comment</script>"}`
	issueDetails := map[string]any{"Account": "Work · octocat", "Action": "Create GitHub issue", "Repository": "octo/demo", "Title": "Fix issue", "Body": "first line\n<script>body</script>", "Labels": []any{"bug"}, "Assignees": []any{"octocat"}, "Milestone": float64(3)}
	commentDetails := map[string]any{"Account": "Work · octocat", "Action": "Add GitHub issue comment", "Repository": "octo/demo", "Issue number": float64(27), "Body": "first line\n<script>comment</script>"}
	const createIssue = "call.github.create_issue"
	const addComment = "call.github.create_issue_comment"
	baseline := githubIssueCommentBaseline + strings.Repeat("a", 64)
	cases := []struct {
		id, action, version, input, baseline string
		details                              map[string]any
	}{
		{"create-issue", createIssue, "1", args, "private-baseline", issueDetails},
		{"comment", addComment, "1", comment, baseline, commentDetails},
		{"legacy-comment", addComment, "1", comment, strings.Repeat("a", 64), nil},
		{"malformed-baseline", addComment, "1", comment, githubIssueCommentBaseline + strings.Repeat("z", 64), nil},
		{"comment-without-body", addComment, "1", `{"owner":"octo","repo":"demo","issueNumber":27}`, baseline, nil},
		{"invalid-issue-number", addComment, "1", strings.Replace(comment, `27`, `9007199254740993`, 1), baseline, nil},
		{"private-input", addComment, "1", strings.Replace(comment, "{", `{"issueNodeId":"must-stay-private",`, 1), baseline, nil},
		{"different-action", "call.github.update_issue", "1", args, "private-baseline", nil},
		{"future-version", createIssue, "2", args, "private-baseline", nil},
		{"unknown-input", createIssue, "1", strings.Replace(args, "{", `{"callback":"private-callback",`, 1), "private-baseline", nil},
		{"invalid-input", createIssue, "1", strings.Replace(args, `"bug"`, `null`, 1), "private-baseline", nil},
		{"account-changed", createIssue, "1", args, "private-baseline", issueDetails},
	}
	if err := f.store.Update("test.generic_approval_preview", "talk", "run", func(st *state.State) error {
		st.Runs = append(st.Runs, state.Run{ID: "run", BotID: "bot", ConversationID: "talk", WorkItemID: "work", Role: "worker", Status: "waiting_approval"})
		st.WorkItems = append(st.WorkItems, work.WorkItem{ID: "work", BotID: "bot", ConversationID: "talk", ActiveRunID: "run", Status: "waiting_approval"})
		actions := []string{createIssue, addComment}
		st.Connections = append(st.Connections, connectors.Connection{ID: "github", AppID: "github", Alias: "Work", Subject: "octocat", Status: "active", Revision: 1, CanSend: true, Actions: actions})
		st.SetInstalled("github", true)
		st.ConnectionGrants = append(st.ConnectionGrants, connectors.ConnectionGrant{ID: "github-grant", WorkItemID: "work", BotID: "bot", ConnectionID: "github", Revision: 1, Actions: actions})
		st.WorkBindings = append(st.WorkBindings, connectors.WorkBinding{ID: "github-binding", WorkItemID: "work", BotID: "bot", ConnectionID: "github",
			GrantID: "github-grant", GrantRevision: 1, ConnectionRevision: 1, Actions: actions})
		for _, tc := range cases {
			expires := time.Now().Add(time.Hour).Format(time.RFC3339Nano)
			sealed, err := connectors.SealPayload(vault, tc.id, connectors.ConnectorPayload{Input: json.RawMessage(tc.input), Resource: "private-resource", Body: "private-unrelated-body", RemoteDigest: "private-digest"})
			if err != nil {
				return err
			}
			st.ConnectorIntents = append(st.ConnectorIntents, connectors.ConnectorIntent{ID: tc.id, ApprovalID: tc.id, WorkItemID: "work", OriginRunID: "run", BotID: "bot", ConnectionID: "github", BindingID: "github-binding", ConnectionRevision: 1,
				Action: tc.action, Version: tc.version, SealedPayload: sealed, Baseline: tc.baseline, PayloadDigest: "private-payload-digest", Status: "awaiting_approval", Expires: expires})
			st.Approvals = append(st.Approvals, state.Approval{ID: tc.id, IntentID: tc.id, RunID: "run", Digest: "frozen", Tool: connectors.ToolName("github", tc.action), Status: "pending", Expires: expires})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	invoke := func(device testDevice, id, decision string) *httptest.ResponseRecorder {
		cmd := envelope(t, f, "approval.decide", id, map[string]string{"digest": "frozen", "decision": decision})
		return request(device, "POST", "/sync/v1/commands", cmd)
	}
	wantStatus(t, request(viewer, "GET", "/sync/v1/approvals/create-issue", nil), 403)
	wantStatus(t, invoke(viewer, "create-issue", "approved"), 403)
	for _, tc := range cases {
		res := request(approver, "GET", "/sync/v1/approvals/"+tc.id, nil)
		wantStatus(t, res, 200)
		preview := parseResponse[struct {
			CanApprove bool
			Details    map[string]any
		}](t, res)
		if tc.details != nil {
			if !preview.CanApprove || !reflect.DeepEqual(preview.Details, tc.details) {
				t.Fatalf("unexpected preview %s", res.Body)
			}
		} else {
			if preview.CanApprove || len(preview.Details) != 0 {
				t.Fatalf("unexpected preview %s", res.Body)
			}
			wantStatus(t, invoke(approver, tc.id, "approved"), 403)
		}
	}
	st, _ := f.store.Snapshot()
	if len(st.Sync.Receipts) != 0 || st.Approval("create-issue").Status != "pending" {
		t.Fatal("preview or refused decisions mutated state")
	}
	approved := envelope(t, f, "approval.decide", "create-issue", map[string]string{"digest": "frozen", "decision": "approved"})
	first := request(approver, "POST", "/sync/v1/commands", approved)
	wantStatus(t, first, 200)
	wantStatus(t, invoke(second, "comment", "approved"), 200)
	if err := f.store.Update("test.connection_changed", "", "", func(st *state.State) error {
		st.Connection("github").Revision++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, invoke(approver, "account-changed", "approved"), 403)
	replayed := request(approver, "POST", "/sync/v1/commands", approved)
	wantStatus(t, replayed, 200)
	if first.Body.String() != replayed.Body.String() {
		t.Fatal("replay did not return the original receipt")
	}
	wantStatus(t, invoke(approver, "unknown-input", "deferred"), 200)
	wantStatus(t, invoke(approver, "unknown-input", "rejected"), 200)
	st, _ = f.store.Snapshot()
	if st.Intent("create-issue").Status != "approved" || st.Intent("comment").Status != "approved" || st.Intent("unknown-input").Status != "rejected" || len(st.Sync.Receipts) != 4 {
		t.Fatal("eligible decision was not recorded")
	}
	if got := st.Intent("create-issue").ApprovedBy; got != (connectors.ApprovalActor{DeviceID: approver.id}) {
		t.Fatal("audit did not retain the original approving device")
	}
	if st.Intent("unknown-input").ApprovedBy != (connectors.ApprovalActor{}) {
		t.Fatal("audit recorded a rejected operation as approved")
	}
	for _, response := range []*httptest.ResponseRecorder{first, replayed, request(second, "GET", "/sync/v1/approvals/create-issue", nil), request(second, "GET", "/sync/v1/conversations/talk", nil)} {
		wantStatus(t, response, 200)
		if strings.Contains(response.Body.String(), approver.id) {
			t.Fatal("remote projection exposed approval audit identity")
		}
	}
}
