package main

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestDesktopInputSeparatesCredentialsFromOwnership(t *testing.T) {
	for _, test := range []struct {
		name  string
		frame string
		key   string
		valid bool
	}{
		{"credential", "\" test-key \"\n", "test-key", true},
		{"empty credential", "\"\"\n", "", true},
		{"oversized credential", `"` + strings.Repeat("x", 513) + "\"\n", "", false},
		{"oversized frame", `"` + strings.Repeat("x", 4096) + "\"\n", "", false},
		{"malformed frame", "{\n", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			key, done := readDesktopInput(reader)
			if _, err := io.WriteString(writer, test.frame); err != nil {
				t.Fatal(err)
			}
			select {
			case got, ok := <-key:
				if got != test.key || ok != test.valid {
					t.Fatalf("credential validity = %t, want %t", ok, test.valid)
				}
			case <-time.After(time.Second):
				t.Fatal("credential read waited for the desktop to close")
			}
			select {
			case <-done:
				t.Fatal("desktop should still own the host with stdin open")
			default:
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("host missed the desktop pipe closing")
			}
		})
	}
}

func TestDesktopInputDetectsOwnerExitBeforeCredential(t *testing.T) {
	for _, input := range []string{"", `"incomplete`} {
		key, done := readDesktopInput(strings.NewReader(input))
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("host missed the desktop closing before the credential arrived")
		}
		if _, ok := <-key; ok {
			t.Fatal("host received a credential without a complete frame")
		}
	}
}
