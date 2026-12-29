package engine

import "testing"

func TestExternalACPGemini(t *testing.T) {
	testExternalACP(t, "gemini", "gemini", []string{"--acp"}, acpContract{Model: "gemini-2.5-pro", Legacy: true})
}
