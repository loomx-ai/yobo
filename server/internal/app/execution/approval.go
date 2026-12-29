package execution

import (
	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/bots"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

func botApprovalMode(b bots.Bot) string { return botconfig.ApprovalMode(b) }

// Older Runs retain their interactive policy; only newly accepted work inherits the Bot default.
func runApprovalMode(r state.Run) string {
	if !engine.SupportsApprovalModes(r.Engine) {
		return ""
	}
	if r.ApprovalMode == "" {
		return "ask"
	}
	return r.ApprovalMode
}
