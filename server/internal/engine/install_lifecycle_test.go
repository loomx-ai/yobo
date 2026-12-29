//go:build unix

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func readFixturePID(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func waitForInstallation(t *testing.T, m *RuntimeManager, name string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		m.mu.Lock()
		busy := m.installing[name]
		m.mu.Unlock()
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Error("installation did not finish")
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func closeRuntimeManager(t *testing.T, m *RuntimeManager) {
	t.Helper()
	done := make(chan struct{})
	go func() { m.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not cancel and join installation")
	}
}

func TestRuntimeCloseCancelsNPMInstallation(t *testing.T) {
	m := isolatedRuntimes(t)
	userRuntime := newProbeFixture(t, "user-installation", false)
	if err := m.Detect(userRuntime.paths()).Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	started, pidFile, childFile := filepath.Join(dir, "started"), filepath.Join(dir, "pid"), filepath.Join(dir, "child")
	script := fmt.Sprintf("#!/bin/sh\necho $$ > %q\n/bin/sleep 60 &\necho $! > %q\n: > %q\nwait\n", pidFile, childFile, started)
	if err := os.WriteFile(filepath.Join(dir, "npm"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	m.Install("codex")
	waitForProbe(t, started)
	pid, child := readFixturePID(t, pidFile), readFixturePID(t, childFile)
	t.Cleanup(func() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		_ = syscall.Kill(child, syscall.SIGKILL)
		waitForInstallation(t, m, "codex")
	})
	before := m.Infos()
	closeRuntimeManager(t, m)
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatal("npm process survived Close", err)
	}
	deadline := time.Now().Add(time.Second)
	for !errors.Is(syscall.Kill(child, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			t.Fatal("npm child process survived Close")
		}
		time.Sleep(time.Millisecond)
	}
	if paths, _ := filepath.Glob(filepath.Join(m.dir, "install-*")); len(paths) != 0 {
		t.Fatal("Close returned before temporary install cleanup", paths)
	}
	if _, err := os.Stat(filepath.Join(m.dir, "codex")); !os.IsNotExist(err) {
		t.Fatal("cancelled installation was activated", err)
	}
	if _, err := os.Stat(userRuntime.path); err != nil || !reflect.DeepEqual(before, m.Infos()) {
		t.Fatal("shutdown changed the user installation or published runtime state", err)
	}
}

func TestRuntimeInstallationCleansChildrenAfterNPMExits(t *testing.T) {
	for _, exitCode := range []int{0, 7} {
		t.Run(fmt.Sprintf("exit=%d", exitCode), func(t *testing.T) {
			m := isolatedRuntimes(t)
			dir := t.TempDir()
			childFile := filepath.Join(dir, "child")
			pending := childFile + ".tmp"
			script := fmt.Sprintf("#!/bin/sh\n/bin/sleep 60 &\necho $! > %q\n/bin/mv %q %q\nexit %d\n", pending, pending, childFile, exitCode)
			if err := os.WriteFile(filepath.Join(dir, "npm"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			m.Install("codex")
			waitForProbe(t, childFile)
			child := readFixturePID(t, childFile)
			t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
			waitForInstallation(t, m, "codex")
			deadline := time.Now().Add(time.Second)
			for !errors.Is(syscall.Kill(child, 0), syscall.ESRCH) {
				if time.Now().After(deadline) {
					t.Fatal("npm child survived after its parent exited and installation completed")
				}
				time.Sleep(time.Millisecond)
			}
			if paths, _ := filepath.Glob(filepath.Join(m.dir, "install-*")); len(paths) != 0 {
				t.Fatal("installation returned before temporary directory cleanup", paths)
			}
		})
	}
}

type installTestTransport func(*http.Request) (*http.Response, error)

func (f installTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func routeInstallHTTP(t *testing.T, base, destination string) {
	t.Helper()
	original := http.DefaultTransport
	localURL, _ := url.Parse(destination)
	http.DefaultTransport = installTestTransport(func(r *http.Request) (*http.Response, error) {
		if !strings.HasPrefix(r.URL.String(), base+"/") {
			return nil, fmt.Errorf("unexpected external request: %s", r.URL.Host)
		}
		request := r.Clone(r.Context())
		request.URL.Scheme, request.URL.Host = localURL.Scheme, localURL.Host
		return original.RoundTrip(request)
	})
	t.Cleanup(func() { http.DefaultTransport = original })
}

func TestRuntimeCloseCancelsQoderDownload(t *testing.T) {
	m := isolatedRuntimes(t)
	started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "manifest.json") {
			arch := runtime.GOARCH
			if runtime.GOOS == "linux" && arch == "amd64" {
				arch = "amd64-baseline"
			}
			version := installVersions["qoder"]
			_ = json.NewEncoder(w).Encode(object{"latest": version, "files": []any{object{"os": runtime.GOOS, "arch": arch, "url": qoderDownloadBase + "/releases/" + version + "/qoder.tar.gz", "sha256": strings.Repeat("0", 64)}}})
			return
		}
		_, _ = w.Write([]byte("partial-archive"))
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	routeInstallHTTP(t, qoderDownloadBase, server.URL)
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }); waitForInstallation(t, m, "qoder") })
	m.Install("qoder")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("fixture download did not start")
	}
	before := m.Infos()
	closeRuntimeManager(t, m)
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("HTTP download survived Close")
	}
	if paths, _ := filepath.Glob(filepath.Join(m.dir, "install-*")); len(paths) != 0 {
		t.Fatal("Close returned before download cleanup", paths)
	}
	if _, err := os.Stat(filepath.Join(m.dir, "qoder")); !os.IsNotExist(err) {
		t.Fatal("cancelled download was activated", err)
	}
	if !reflect.DeepEqual(before, m.Infos()) {
		t.Fatal("closed runtime manager published download results")
	}
}

func TestRuntimeCloseCancelsNodePreparation(t *testing.T) {
	m := isolatedRuntimes(t)
	started, cancelled := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "SHASUMS256.txt") {
			arch := map[string]string{"arm64": "arm64", "amd64": "x64"}[runtime.GOARCH]
			fmt.Fprintf(w, "%s  node-v22.22.2-%s-%s.tar.gz\n", strings.Repeat("0", 64), runtime.GOOS, arch)
			return
		}
		_, _ = w.Write([]byte("partial-node-archive"))
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	t.Cleanup(server.Close)
	routeInstallHTTP(t, "https://nodejs.org", server.URL)
	// Exercise the Node preparation path independently of whether this machine
	// has npm installed. Production calls it inside the tracked Install task.
	done := make(chan error, 1)
	go func() { done <- m.prepareNode(m.ctx) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("Node fixture download did not start")
	}
	m.Close()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("Node preparation did not return cancellation", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Node preparation survived manager cancellation")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("Node HTTP request survived cancellation")
	}
	if entries, _ := os.ReadDir(m.dir); len(entries) != 0 {
		t.Fatal("cancelled Node preparation left files or activated Node", entries)
	}
}
