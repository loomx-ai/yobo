package engine

import "testing"

func TestExternalACPCopilot(t *testing.T) {
	testExternalACP(t, "copilot", "copilot", []string{"--acp", "--stdio"}, acpContract{Model: "provider/model", Legacy: true, Config: true, Close: true})
}
