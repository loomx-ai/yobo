package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExclusiveLock(t *testing.T) {
	name := filepath.Join(t.TempDir(), "service.lock")
	open := func() *os.File {
		file, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { file.Close() })
		return file
	}
	first, second := open(), open()
	if err := TryLock(first); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(second); err == nil {
		t.Fatal("two writers acquired an exclusive lock")
	}
	if err := Unlock(first); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(second); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(first); err != nil {
		t.Fatal(err)
	}
}

func TestDirectoryReplacementAndFreeSpace(t *testing.T) {
	parent := t.TempDir()
	path := filepath.Join(parent, "working folder")
	identify := func() [2]uint64 {
		device, inode, err := DirectoryID(path)
		if err != nil {
			t.Fatal(err)
		}
		return [2]uint64{device, inode}
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	before := identify()
	if before != identify() {
		t.Fatal("directory identity changed on reopen")
	}
	if err := Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if before == identify() {
		t.Fatal("replacement directory reused the original identity")
	}
	if available, err := AvailableSpace(path); err != nil || available == 0 {
		t.Fatalf("free space: %d, %v", available, err)
	}
}
