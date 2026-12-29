package engine

import (
	"strings"
	"testing"
)

func TestExternalACPCursor(t *testing.T) {
	testExternalACP(t, "cursor", "cursor-agent", []string{"acp"}, acpContract{Model: "auto-select", Legacy: true})
}

func TestExternalACPCursorLocalStream(t *testing.T) {
	if !cursorLocal(RuntimeInfo{Engine: "cursor", Path: "cursor-agent-local"}) || cursorLocal(RuntimeInfo{Engine: "cursor", Path: "cursor-agent"}) {
		t.Fatal("unexpected Cursor transport")
	}
	frames := `{"type":"system","subtype":"init","session_id":"one"}
{"type":"thinking","subtype":"delta","text":"ignore"}
{"type":"assistant","timestamp_ms":1,"session_id":"one","message":{"content":[{"type":"text","text":"TEST"}]}}
{"type":"assistant","timestamp_ms":2,"session_id":"one","message":{"content":[{"type":"text","text":"42"}]}}
{"type":"assistant","session_id":"one","message":{"content":[{"type":"text","text":"TEST42"}]}}
`
	var output strings.Builder
	var session string
	result := `{"type":"result","subtype":"success","is_error":false,"session_id":"one","result":"TEST42"}`
	text, id, err := readCursorReply(strings.NewReader(frames+result), Input{
		Progress: func(chunk string) { output.WriteString(chunk) },
		Native:   func(value string) { session = value },
	})
	if err != nil || id != "one" || id != session || text != "TEST42" || text != output.String() {
		t.Fatal(text, id, output.String(), err)
	}
	if _, _, err := readCursorReply(strings.NewReader(frames), Input{}); err == nil {
		t.Fatal("accepted an incomplete stream")
	}
}
