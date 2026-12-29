package engine

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const qoderDownloadBase = "https://qoder-ide.oss-accelerate.aliyuncs.com/qodercli"

func (m *RuntimeManager) installQoder(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(m.dir, "install-qoder-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	if err = downloadQoder(ctx, &http.Client{Timeout: 5 * time.Minute}, qoderDownloadBase, temp); err != nil {
		return err
	}
	check := m.find(ctx, "qoder", managedExecutable(temp, "qoder"))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if check.Version != installVersions["qoder"] || (check.Status != "ready" && check.Status != "authentication_required") {
		return errors.New("The installed Qoder version failed verification.")
	}
	return m.activateRuntime(ctx, temp, "qoder")
}

// Use the same native archives and checksums as the official installer, in an app-private directory.
func downloadQoder(ctx context.Context, client *http.Client, base, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return errors.New("Automatic Qoder installation is supported only on macOS and Linux.")
	}
	version := installVersions["qoder"]
	get := func(url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			return nil, err
		}
		r, err := client.Do(req)
		if err == nil && r.StatusCode != http.StatusOK {
			r.Body.Close()
			return nil, fmt.Errorf("Qoder download failed: HTTP %d", r.StatusCode)
		}
		return r, err
	}
	r, err := get(base + "/channels/" + version + "/manifest.json")
	if err != nil {
		return err
	}
	var manifest struct {
		Latest string `json:"latest"`
		Files  []struct {
			OS, Arch, URL, SHA256 string
		} `json:"files"`
	}
	err = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&manifest)
	r.Body.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || manifest.Latest != version {
		return errors.New("Qoder download manifest version verification failed.")
	}
	arch := runtime.GOARCH
	if runtime.GOOS == "linux" && arch == "amd64" {
		arch = "amd64-baseline"
	}
	for _, file := range manifest.Files {
		if file.OS != runtime.GOOS || file.Arch != arch {
			continue
		}
		checksum, err := hex.DecodeString(file.SHA256)
		if err != nil || len(checksum) != sha256.Size || !strings.HasPrefix(file.URL, base+"/releases/"+version+"/") {
			return errors.New("The Qoder download manifest is invalid.")
		}
		r, err := get(file.URL)
		if err != nil {
			return err
		}
		defer r.Body.Close()
		archive, err := os.CreateTemp(dir, "qoder-*.tar.gz")
		if err != nil {
			return err
		}
		defer os.Remove(archive.Name())
		defer archive.Close()
		hash := sha256.New()
		n, err := io.Copy(io.MultiWriter(archive, hash), contextReader{ctx: ctx, reader: io.LimitReader(r.Body, (256<<20)+1)})
		if err != nil {
			return err
		}
		if n > 256<<20 || hex.EncodeToString(hash.Sum(nil)) != strings.ToLower(file.SHA256) {
			return errors.New("Qoder download integrity verification failed.")
		}
		if _, err = archive.Seek(0, io.SeekStart); err != nil {
			return err
		}
		gz, err := gzip.NewReader(archive)
		if err != nil {
			return err
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			header, err := tr.Next()
			if err != nil {
				return fmt.Errorf("The Qoder archive is missing the executable: %w", err)
			}
			if header.Name != "qodercli" && header.Name != "./qodercli" {
				continue
			}
			if header.Typeflag != tar.TypeReg || header.Size <= 0 || header.Size > 256<<20 {
				return errors.New("The executable in the Qoder archive is invalid.")
			}
			p := managedExecutable(dir, "qoder")
			if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
				return err
			}
			f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0700)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, contextReader{ctx: ctx, reader: tr})
			closeErr := f.Close()
			if err != nil {
				return err
			}
			return closeErr
		}
	}
	return errors.New("No native Qoder package is available for this system.")
}
