package engine

import "testing"

func TestExternalACPKimi(t *testing.T) {
	testExternalACP(t, "kimi", "kimi", []string{"acp"}, acpContract{Model: "provider/model", Config: true, Close: true})
}
