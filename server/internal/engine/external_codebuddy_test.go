package engine

import "testing"

func TestExternalACPCodeBuddy(t *testing.T) {
	testExternalACP(t, "codebuddy", "codebuddy", []string{"--acp"}, acpContract{Model: "custom-local:provider/model", Legacy: true, Config: true})
}
