package devicesync

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

const githubIssueCommentBaseline = "github-issue-comment-v1:"

type connectorApproval struct {
	intent  connectors.ConnectorIntent
	account string
	ready   bool
}

func connectorApprovalFor(st *state.State, a *state.Approval, run *state.Run) connectorApproval {
	in := st.Intent(a.IntentID)
	if in == nil {
		return connectorApproval{}
	}
	out := connectorApproval{intent: *in}
	if in.Version != connectors.ActionVersion || in.Baseline == "" || in.PayloadDigest == "" ||
		in.ApprovalID != a.ID || in.OriginRunID != run.ID || in.BotID != run.BotID || in.WorkItemID != run.WorkItemID {
		return out
	}
	switch in.Action {
	case "mail_send_message", "mail_reply_message", "mail_forward_message", "mail_mark_read", "mail_mark_unread", "mail_move_message", "mail_delete_message", "call.github.create_issue":
	case "call.github.create_issue_comment":
		// Older gateways froze only the connection for comments.
		encoded, ok := strings.CutPrefix(in.Baseline, githubIssueCommentBaseline)
		if !ok || len(encoded) != 2*sha256.Size {
			return out
		}
		if _, err := hex.DecodeString(encoded); err != nil {
			return out
		}
	default:
		return out
	}
	conn := st.Connection(in.ConnectionID)
	if conn != nil && connectors.Allows(*conn, in.Action) && conn.Revision == in.ConnectionRevision &&
		conn.Status == "active" && conn.CanSend && !conn.RevokedLocally {
		out.account = conn.Alias + " · " + conn.Subject
		out.ready = true
	}
	return out
}

func (h *Host) connectorApprovalDetails(a connectorApproval) (connectors.ConnectorPayload, map[string]any) {
	if !a.ready || h.Connections == nil {
		return connectors.ConnectorPayload{}, nil
	}
	preview, err := h.Connections.PreviewFrozen(a.intent, a.account)
	if err != nil {
		return connectors.ConnectorPayload{}, nil
	}
	if strings.HasPrefix(a.intent.Action, "mail_") {
		return preview.Payload, approvalMailDetails(preview)
	}
	return preview.Payload, githubApprovalDetails(preview)
}

func githubApprovalDetails(preview connectors.ConnectorPreview) map[string]any {
	var input map[string]json.RawMessage
	raw := preview.Payload.Input
	if len(raw) > 96<<10 || json.Unmarshal(raw, &input) != nil {
		return nil
	}
	issueComment := preview.Action == "call.github.create_issue_comment"
	action := "Create GitHub issue"
	if issueComment {
		action = "Add GitHub issue comment"
	}
	details := map[string]any{"Account": preview.Account, "Action": action}
	var owner, repository string
	// Project only the fields dispatched by this specific action version.
	for key, value := range input {
		if bytes.Equal(value, []byte("null")) {
			return nil
		}
		switch key {
		case "owner", "repo", "title", "body":
			var text string
			if json.Unmarshal(value, &text) != nil || !approvalFileText(text) || (key != "body" && strings.TrimSpace(text) == "") {
				return nil
			}
			switch key {
			case "owner":
				owner = text
			case "repo":
				repository = text
			case "title":
				if issueComment {
					return nil
				}
				details["Title"] = text
			case "body":
				details["Body"] = text
			}
		case "issueNumber":
			var issueNumber int64
			if !issueComment || json.Unmarshal(value, &issueNumber) != nil || issueNumber < 1 || issueNumber > 1<<53-1 {
				return nil
			}
			details["Issue number"] = issueNumber
		case "assignees", "labels":
			if issueComment {
				return nil
			}
			var items []*string
			if json.Unmarshal(value, &items) != nil {
				return nil
			}
			texts := make([]string, 0, len(items))
			for _, item := range items {
				if item == nil || !approvalFileText(*item) || strings.TrimSpace(*item) == "" {
					return nil
				}
				texts = append(texts, *item)
			}
			label := "Labels"
			if key == "assignees" {
				label = "Assignees"
			}
			details[label] = texts
		case "milestone":
			var milestone int
			if issueComment || json.Unmarshal(value, &milestone) != nil || milestone < 1 {
				return nil
			}
			details["Milestone"] = milestone
		default:
			return nil
		}
	}
	if owner == "" || !safeToken(owner) || repository == "" || repository == "." || repository == ".." ||
		!safeToken(strings.ReplaceAll(repository, ".", "")) {
		return nil
	}
	if issueComment {
		if details["Issue number"] == nil || details["Body"] == nil {
			return nil
		}
	} else if details["Title"] == nil {
		return nil
	}
	details["Repository"] = owner + "/" + repository
	return details
}
