package engine

import "testing"

func TestExternalACPGrok(t *testing.T) {
	testExternalACP(t, "grok", "grok", []string{"agent", "stdio"}, acpContract{Model: "local", Legacy: true, Config: true, Close: true})
}
