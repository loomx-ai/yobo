package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestExternalACPMiMo(t *testing.T) {
	testExternalACP(t, "mimo", "mimo", []string{"acp"}, acpContract{Model: "local/model", Config: true, Legacy: true})
}

func TestExternalACPMiMoLateText(t *testing.T) {
	host, _, _ := fakeACPHost(t, "mimo")
	var streamed strings.Builder
	text, err := host.Execute(codexTestContext(t), Input{
		Engine: "mimo", Prompt: "late-mimo-text",
		Progress: func(chunk string) { streamed.WriteString(chunk) },
	})
	if err != nil || text != "first last" || text != streamed.String() {
		t.Fatal(text, streamed.String(), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitForMiMoText(ctx, make(chan struct{})); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
