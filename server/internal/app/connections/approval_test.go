package connections

import (
	"testing"
	"time"

	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

func TestFullOutboundAllowanceStopsAtTwentyFive(t *testing.T) {
	st := state.State{}
	r := state.Run{Engine: "codex", ApprovalMode: "full"}
	in := connectors.ConnectorIntent{BotID: "bot", ConnectionID: "account", Action: "mail_send_message", Created: state.Now()}
	for i := 0; i < 25; i++ {
		if !fullApproval(&st, r, in) {
			t.Fatal("daily allowance exhausted early", i)
		}
		old := in
		old.Status = "approved"
		st.ConnectorIntents = append(st.ConnectorIntents, old)
	}
	if fullApproval(&st, r, in) {
		t.Fatal("26th outbound action did not require confirmation")
	}
	in.Created = stamp(time.Now().Add(24 * time.Hour))
	if !fullApproval(&st, r, in) {
		t.Fatal("daily allowance did not reset")
	}
}
