package client

import (
	"bytes"
	"database/sql"
	"errors"
	"testing"
)

func TestDesktopCacheEvictsLeastRecentlyViewedAndPreservesSavedHistory(t *testing.T) {
	directory := t.TempDir()
	db, err := OpenCache(directory, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	write := func(name string, size int) error {
		return StoreCache(db, name, bytes.Repeat([]byte{'x'}, size), 16, 20, nil)
	}
	for _, name := range []string{"detail/seen", "detail/stale", "history/talk", "outbox/talk"} {
		if err := write(name, 8); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReadCache(directory, "detail/seen"); err != nil {
		t.Fatal(err)
	}
	if err := write("detail/new", 8); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCache(directory, "detail/stale"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("least recently accessed entry survived: %v", err)
	}
	if err := write("file/too-large", 13); err == nil {
		t.Fatal("saved file exceeded the independent history budget")
	}
	for _, name := range []string{"detail/seen", "detail/new", "history/talk", "outbox/talk"} {
		if _, err := ReadCache(directory, name); err != nil {
			t.Fatalf("cache entry %s was lost: %v", name, err)
		}
	}
}
