package engine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"

	"runtime"
	"strings"

	"testing"
)

func TestQoderDownload(t *testing.T) {
	for _, mode := range []string{"valid", "checksum", "version", "symlink", "missing"} {
		t.Run(mode, func(t *testing.T) {
			var archive bytes.Buffer
			gz := gzip.NewWriter(&archive)
			tw := tar.NewWriter(gz)
			content := "#!/bin/sh\necho 1.1.50\n"
			header := &tar.Header{Name: "qodercli", Mode: 0700, Size: int64(len(content)), Typeflag: tar.TypeReg}
			if mode == "missing" {
				header.Name = "../../escaped"
			}
			if mode == "symlink" {
				header.Typeflag, header.Linkname, header.Size = tar.TypeSymlink, "/outside", 0
			}
			if err := tw.WriteHeader(header); err != nil {
				t.Fatal(err)
			}
			if header.Size > 0 {
				_, _ = tw.Write([]byte(content))
			}
			_ = tw.Close()
			_ = gz.Close()
			sum := sha256.Sum256(archive.Bytes())
			checksum := hex.EncodeToString(sum[:])
			if mode == "checksum" {
				checksum = strings.Repeat("0", 64)
			}
			version := installVersions["qoder"]
			arch := runtime.GOARCH
			if runtime.GOOS == "linux" && arch == "amd64" {
				arch = "amd64-baseline"
			}
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "manifest.json") {
					latest := version
					if mode == "version" {
						latest = "other"
					}
					_ = json.NewEncoder(w).Encode(object{"latest": latest, "files": []any{object{"os": runtime.GOOS, "arch": arch, "url": server.URL + "/releases/" + version + "/qoder.tar.gz", "sha256": checksum}}})
					return
				}
				_, _ = w.Write(archive.Bytes())
			}))
			defer server.Close()
			dir := t.TempDir()
			err := downloadQoder(context.Background(), server.Client(), server.URL, dir)
			if mode != "valid" {
				if err == nil {
					t.Fatal("accepted invalid download", mode)
				}
				if _, err := os.Stat(managedExecutable(dir, "qoder")); !os.IsNotExist(err) {
					t.Fatal("invalid download installed an executable")
				}
				return
			}
			b, readErr := os.ReadFile(managedExecutable(dir, "qoder"))
			if err != nil || readErr != nil || string(b) != content {
				t.Fatal("native executable missing", err, readErr)
			}
		})
	}
}
