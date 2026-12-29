package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAttachmentSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	for _, data := range []string{"first", "replacement"} {
		file, path, err := WriteAttachmentBytes(dir, "item", "sample file.txt", []byte(data))
		if err != nil {
			t.Fatal(err)
		}
		if path != filepath.Join(dir, "item.txt") || file.Name != "sample file.txt" {
			t.Fatalf("unexpected attachment: %v at %q", file, path)
		}
		body, err := os.ReadFile(path)
		if err != nil || string(body) != data {
			t.Fatalf("reopened attachment: %q, %v", body, err)
		}
	}
}
