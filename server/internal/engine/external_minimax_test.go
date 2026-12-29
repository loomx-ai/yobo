package engine

import "testing"

func TestExternalACPMiniMax(t *testing.T) {
	testExternalACP(t, "minimax", "mcode", []string{"acp"}, acpContract{Model: "custom_provider:local/provider/model", Legacy: true, Config: true, Close: true})
}
