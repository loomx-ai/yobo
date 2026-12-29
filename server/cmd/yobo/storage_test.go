package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultDataDir(t *testing.T) {
	root := t.TempDir()
	current, legacy := filepath.Join(root, ".yobo"), filepath.Join(root, "Yobo")
	check := func(want string) {
		t.Helper()
		got, err := defaultDataDir(current, legacy)
		if got != want || (err != nil) != (want == "") {
			t.Fatalf("got (%q, %v), want %q", got, err, want)
		}
	}
	mkdir := func(path string) {
		t.Helper()
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	check(current)
	mkdir(filepath.Join(legacy, "Local Storage"))
	check(current)
	mkdir(filepath.Join(legacy, "workspace"))
	check(legacy)
	mkdir(filepath.Join(current, "files"))
	check("") // Never silently choose between two existing histories.
}
