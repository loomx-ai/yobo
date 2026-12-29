package hosted

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFileTransferVerifiesContentAndUsesSession(t *testing.T) {
	const checksum = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("file request did not use the authenticated session")
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/yobo/files":
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "hello" || r.Header.Get("X-File-Name") != "test%20file.txt" || r.Header.Get("Content-Type") != "text/plain" {
				t.Error("upload lost the file or its metadata")
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "remote/file", "checksum": checksum, "size": 5})
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/v1/yobo/files/remote%2Ffile":
			_, _ = io.WriteString(w, "hello")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := New(server.Client(), server.URL, "fixture")
	id, err := client.Upload(context.Background(), "test file.txt", "text/plain", checksum, []byte("hello"))
	if err != nil || id != "remote/file" {
		t.Fatalf("upload: %q, %v", id, err)
	}
	meta := Attachment{FileID: id, Size: 5, Checksum: checksum}
	data, err := client.Download(context.Background(), meta, 10)
	if err != nil || string(data) != "hello" {
		t.Fatalf("download: %q, %v", data, err)
	}
	meta.Checksum = "wrong"
	if _, err := client.Download(context.Background(), meta, 10); err == nil {
		t.Fatal("download accepted a mismatched checksum")
	}
}

func TestJSONDistinguishesUnauthorizedFromProviderRejection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/yobo/unauthorized" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":"authorization_in_progress"}}`)
	}))
	defer server.Close()

	client := New(server.Client(), server.URL, "fixture")
	if err := client.JSON(context.Background(), http.MethodGet, "/unauthorized", nil, nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("401: %v", err)
	}
	if err := client.JSON(context.Background(), http.MethodGet, "/rejected", nil, nil); err == nil || err.Error() != "An authorization is already in progress" {
		t.Fatalf("provider rejection: %v", err)
	}
}
