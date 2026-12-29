package devicesync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

const approvalFilePreviewLimit = 64 << 10

type fileApproval struct {
	path, content, baseline string
}

type fileApprovalScope struct {
	workdir, conversation string
	readBaseline          bool
}

func workspaceFileApproval(a *state.Approval) fileApproval {
	if a.IntentID != "" || a.Tool != "write_file" || (a.Status != "pending" && a.Status != "deferred") {
		return fileApproval{}
	}
	// Native Harness requests have no Yobo workspace baseline.
	if a.Baseline != "missing" {
		if sum, err := hex.DecodeString(a.Baseline); err != nil || len(sum) != sha256.Size {
			return fileApproval{}
		}
	}
	var args map[string]json.RawMessage
	var target string
	var content *string
	if json.Unmarshal(a.Arguments, &args) != nil || json.Unmarshal(args["path"], &target) != nil ||
		json.Unmarshal(args["content"], &content) != nil || content == nil {
		return fileApproval{}
	}
	path, err := workspace.LocalPath(target)
	if err != nil || path == "." || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return fileApproval{}
	}
	return fileApproval{path: path, content: *content, baseline: a.Baseline}
}

func (f fileApproval) scope(st *state.State, device state.SyncDevice, run *state.Run) fileApprovalScope {
	if f.path == "" || state.IsTerminal(run.Status) || run.Status == "cancelling" {
		return fileApprovalScope{}
	}
	conversation, err := conversationAccess(st, device, run.ConversationID, state.SyncApprove)
	if err != nil || conversation.BotID != run.BotID {
		return fileApprovalScope{}
	}
	scope := fileApprovalScope{workdir: run.Workdir, conversation: run.ConversationID}
	if f.baseline == "missing" || !allowedBot(st, device, run.BotID, state.SyncFiles) {
		return scope
	}
	for _, file := range st.Files {
		if file.ConversationID == run.ConversationID && file.Name == filepath.Base(f.path) &&
			file.Checksum == f.baseline && file.Size <= approvalFilePreviewLimit {
			scope.readBaseline = true
			break
		}
	}
	return scope
}

func (f fileApproval) details(scope fileApprovalScope) (map[string]any, bool) {
	if scope.workdir == "" {
		return nil, false
	}
	action := "Replace file"
	if f.baseline == "missing" {
		action = "Create file"
	}
	details := map[string]any{"Action": action, "File path": f.path}
	if !approvalFileText(f.content) || (f.baseline != "missing" && !scope.readBaseline) {
		return details, false
	}
	root, err := os.OpenRoot(scope.workdir)
	if err != nil {
		return details, false
	}
	defer root.Close()
	info, err := root.Lstat(f.path)
	if f.baseline == "missing" {
		if !errors.Is(err, os.ErrNotExist) {
			return details, false
		}
	} else {
		if err != nil || !info.Mode().IsRegular() {
			return details, false
		}
		file, err := root.Open(f.path)
		if err != nil {
			return details, false
		}
		before, err := workspace.ReadLimited(file, approvalFilePreviewLimit)
		if err != nil || !approvalFileText(string(before)) || digest(before) != f.baseline {
			return details, false
		}
		details["Before"] = string(before)
	}
	details["After"] = f.content
	return details, true
}

func approvalFileText(text string) bool {
	return len(text) <= approvalFilePreviewLimit && utf8.ValidString(text) && strings.IndexFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) < 0
}
