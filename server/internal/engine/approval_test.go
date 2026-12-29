package engine

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestCodexApprovalModesAreScopedToEachExecution(t *testing.T) {
	h, _, path := fakeCodexHost(t)
	for _, mode := range []string{"full", "ask", "auto"} {
		if _, err := h.Execute(codexTestContext(t), Input{Engine: "codex", Prompt: "quick", ApprovalMode: mode}); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(path)
	threads, turns := []object{}, []object{}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "thread-config ") {
			threads = append(threads, decode([]byte(strings.TrimPrefix(line, "thread-config "))))
		}
		if strings.HasPrefix(line, "turn-input ") {
			turns = append(turns, decode([]byte(strings.TrimPrefix(line, "turn-input "))))
		}
	}
	if len(threads) != 3 || len(turns) != 3 {
		t.Fatal("missing per-execution settings", threads, turns)
	}
	for i, mode := range []string{"full", "ask", "auto"} {
		for j, params := range []object{threads[i], turns[i]} {
			for key, want := range codexApproval(mode, j == 1) {
				if !reflect.DeepEqual(params[key], want) {
					t.Fatalf("%s %s: got %v want %v", mode, key, params[key], want)
				}
			}
		}
	}
}

func TestACPApprovalModesAreScopedToEachSession(t *testing.T) {
	h, _, path := fakeACPHost(t, "qoder")
	for _, mode := range []string{"full", "ask", "auto"} {
		if _, err := h.Execute(codexTestContext(t), Input{Engine: "qoder", Prompt: "quick", ApprovalMode: mode}); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, m := range acpLog(t, path) {
		if m.Method == "session/set_mode" {
			p := decode(m.Params)
			got = append(got, str(p, "sessionId")+":"+str(p, "modeId"))
		}
	}
	if strings.Join(got, ",") != "session-1:yolo,session-2:default,session-3:auto" {
		t.Fatal("approval mode leaked between sessions", got)
	}
}
