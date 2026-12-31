package engine

import (
	"context"
	"fmt"
)

func ValidApprovalMode(mode string) bool {
	return mode == "ask" || mode == "auto" || mode == "full"
}

func SupportsApprovalModes(name string) bool {
	return name == "codex" || name == "qoder" || name == "antigravity" || name == "opencode" || ExternalSetup(name) != ""
}

func codexApproval(mode string, turn bool) object {
	if mode == "" {
		return nil
	}
	policy, reviewer, sandbox, kind := "on-request", "user", "workspace-write", "workspaceWrite"
	if mode == "auto" {
		reviewer = "auto_review"
	} else if mode == "full" {
		policy, sandbox, kind = "never", "danger-full-access", "dangerFullAccess"
	}
	p := object{"approvalPolicy": policy, "approvalsReviewer": reviewer}
	if turn {
		p["sandboxPolicy"] = object{"type": kind}
	} else {
		p["sandbox"] = sandbox
	}
	return p
}

// ACP engines without a native reviewer leave residual requests to the host.
func (s *acpServer) setApprovalMode(ctx context.Context, sid, mode string, created object) error {
	if s.isolated {
		// Some CLIs start in an edit or bypass mode. Fail closed if the
		// requested interactive mode cannot be selected before the prompt.
		ask := externalAgents[s.engine].AskMode
		if ask == "" || mode == "full" || str(obj(created, "modes"), "currentModeId") == ask {
			return nil
		}
		_, err := s.client.Call(ctx, "session/set_mode", object{"sessionId": sid, "modeId": ask})
		return err
	}
	if mode == "" {
		return nil
	}
	available := array(obj(created, "modes"), "availableModes")
	if len(available) == 0 {
		return nil
	}
	candidates := []string{"default", "ask"}
	if mode == "auto" {
		candidates = []string{"auto", "default", "ask"}
	} else if mode == "full" {
		candidates = []string{"yolo", "bypassPermissions", "full-access", "default", "ask"}
	}
	for _, id := range candidates {
		for _, v := range available {
			option, _ := v.(map[string]any)
			if str(option, "id") != id {
				continue
			}
			_, err := s.client.Call(ctx, "session/set_mode", object{"sessionId": sid, "modeId": id})
			return err
		}
	}
	return fmt.Errorf("This engine does not support the selected approval mode.")
}
