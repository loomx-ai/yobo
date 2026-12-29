package engine

import "testing"

func TestQwenExternalACP(t *testing.T) {
	testExternalACP(t, "qwen", "qwen", []string{"--acp"}, acpContract{Model: "provider/model(openai-responses)", Legacy: true, Config: true, Close: true})
}
