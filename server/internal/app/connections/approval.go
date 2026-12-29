package connections

import (
	"slices"
	"strings"

	"yobo/server/internal/connectors"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

// Full keeps account grants intact and uses OpenMausBot's default daily outbound allowance.
func fullApproval(st *state.State, r state.Run, in connectors.ConnectorIntent) bool {
	if connectors.IsGenericAction(in.Action) {
		return false
	}
	if !engine.SupportsApprovalModes(r.Engine) || r.ApprovalMode != "full" {
		return false
	}
	if !connectors.IsDelivery(in.Action) && !strings.Contains(in.Action, "create_") {
		return true
	}
	if len(in.Created) < 10 {
		return false
	}
	count := 0
	for _, old := range st.ConnectorIntents {
		if old.BotID == in.BotID && old.ConnectionID == in.ConnectionID && len(old.Created) >= 10 && old.Created[:10] == in.Created[:10] &&
			(connectors.IsDelivery(old.Action) || strings.Contains(old.Action, "create_")) &&
			slices.Contains([]string{"approved", "dispatching", "succeeded", "unknown", "failed"}, old.Status) {
			count++
		}
	}
	return count < 25
}
