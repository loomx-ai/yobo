package eventsource

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestReceiptBatchResumesPastDeferredFiles(t *testing.T) {
	w := Worker{Directory: t.TempDir()}
	dir := filepath.Join(w.Directory, "receipts")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 33; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%064x.json", i)), []byte(fmt.Sprintf(`{"sourceId":"%d"}`, i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	deferred := errors.New("migration pending")
	calls := 0
	accept := func(r WorkerReceipt) error {
		calls++
		if r.SourceID == "32" {
			return nil
		}
		return deferred
	}
	cursor := w.ConsumeReceipts("", accept)
	if calls != 32 || cursor == "" {
		t.Fatalf("expected one bounded batch, got %d calls, %q", calls, cursor)
	}
	if next := w.ConsumeReceipts(cursor, accept); next != "" || calls != 33 {
		t.Fatalf("expected remaining receipt then wrap, got %d calls, %q", calls, next)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 32 {
		t.Fatalf("pending files: %d, %v", len(files), err)
	}
	w.ConsumeReceipts("", func(WorkerReceipt) error { return nil })
	files, err = os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("resumed files: %d, %v", len(files), err)
	}
}
