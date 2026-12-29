package engine

import (
	"strings"
	"testing"
)

func TestStructuredOutputStreamsOnlyItsPublicReply(t *testing.T) {
	var out strings.Builder
	write := streamFinalReply(func(part string) { out.WriteString(part) })
	for _, chunk := range []string{` {`, `"reply" : "`, "hello, "} {
		write(chunk)
	}
	if got := out.String(); got != "hello, " {
		t.Fatalf("live prefix = %q", got)
	}
	for _, r := range `\u4e16\u754c \ud83d\ude0a\n\"done\"","work":{"goal":"private" }}` {
		write(string(r))
	}
	if got := out.String(); got != "hello, \u4e16\u754c 😊\n\"done\"" {
		t.Fatalf("visible text = %q", got)
	}
	out.Reset()
	write = streamFinalReply(func(part string) { out.WriteString(part) })
	write(`{"work":{"reply":"private"},"reply":"public"}`)
	if out.Len() != 0 {
		t.Fatalf("rendered internal field %q", out.String())
	}
}
