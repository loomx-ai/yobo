package engine

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNativeImageInputs(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aPeUAAAAASUVORK5CYII="
	data, _ := base64.StdEncoding.DecodeString(png)
	path := filepath.Join(t.TempDir(), "screenshot.png")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex", "deepseek", "qoder"} {
		t.Run(name, func(t *testing.T) {
			h, _, logPath := fakeHost(t, name)
			var sent atomic.Bool
			in := Input{Engine: name, Prompt: "quick", ImagePaths: []string{path}, InputSent: sent.Store}
			if _, err := h.Execute(codexTestContext(t), in); err != nil {
				t.Fatal(err)
			}
			if !sent.Load() {
				t.Fatal("missing image input signal for submitted prompt")
			}
			if name == "codex" {
				log, err := os.ReadFile(logPath)
				if err != nil {
					t.Fatal(err)
				}
				for _, line := range strings.Split(string(log), "\n") {
					if !strings.HasPrefix(line, "turn-input ") {
						continue
					}
					items := array(decode([]byte(strings.TrimPrefix(line, "turn-input "))), "input")
					if len(items) != 2 || str(items[1].(map[string]any), "type") != "localImage" || str(items[1].(map[string]any), "path") != path {
						t.Fatal("image missing from native turn", items)
					}
					return
				}
				t.Fatal("native turn was not recorded")
			}
			found := false
			for _, entry := range acpLog(t, logPath) {
				if entry.Method != "session/prompt" {
					continue
				}
				items := array(decode(entry.Params), "prompt")
				if len(items) != 2 {
					t.Fatal("image missing from ACP prompt", items)
				}
				image := items[1].(map[string]any)
				if str(image, "type") != "image" || str(image, "mimeType") != "image/png" || str(image, "data") != png {
					t.Fatal("incorrect image content", image)
				}
				found = true
			}
			if !found {
				t.Fatal("ACP prompt was not recorded")
			}
			h.acpServers[name].images = false
			sent.Store(false)
			if _, err := h.Execute(codexTestContext(t), in); err == nil || !strings.Contains(err.Error(), "does not support image attachments") {
				t.Fatal("unsupported images were silently discarded", err)
			}
			if sent.Load() {
				t.Fatal("unsupported prompt reported an image input")
			}
		})
	}
}
