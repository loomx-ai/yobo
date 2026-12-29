// Package statetest provides storage fault injection for tests using a temporary profile.
package statetest

import (
	"os"
	"path/filepath"
	"testing"
)

// BlockConfirmation lets SQLite commit but prevents publication of the pending
// watermark. Call the returned function before reopening the test profile.
func BlockConfirmation(t testing.TB, dir string) func() {
	t.Helper()
	watermark := filepath.Join(dir, "host-watermark")
	if err := os.Rename(watermark, watermark+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(watermark, 0700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(watermark); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(watermark+".saved", watermark); err != nil {
			t.Fatal(err)
		}
	}
}
