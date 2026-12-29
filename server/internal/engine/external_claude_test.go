package engine

import "testing"

func TestClaudeExternalACP(t *testing.T) {
	testExternalACP(t, "claude", "claude-agent-acp", nil, acpContract{Model: "provider/model", Config: true, Close: true})
}
