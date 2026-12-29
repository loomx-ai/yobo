package dingtalk

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const AppID = "dingtalk-personal"
const release = "v1.0.71"
const binaryLimit = 100 << 20

var releaseDigests = map[string]string{
	"darwin-amd64":  "15bdb5c6367ee4d61081d5162a2973e954193a6671f65596d16606ae72289796",
	"darwin-arm64":  "9f6a33341bdcdeace1110c5067c0f54ab059037e26fd8b15258ce307c4ac7897",
	"linux-amd64":   "5fbd26ca9861cefef071b02c0bde05826abb9bc48226bc4644d8f6d3d34dce2f",
	"linux-arm64":   "615b8d5eea72961b008b4b5cbc7c734c6ef88e5d4615e0320deba067cd48d851",
	"windows-amd64": "8d9e0f00d7f58104bbf523bde55fa3517086b139ce3412d4a6b86ddb895bd56",
	"windows-arm64": "11b284aac2a97537afda6acc07a0e7335dfb60be48f21f000eefc8b5aa36671b",
}

type App struct {
	Dir  string
	Path func() string
	mu   sync.Mutex
}

type Profile struct {
	ID           string `json:"profile"`
	Organization string `json:"corpName"`
	Name         string `json:"userName"`
}

type Runtime struct {
	Status         string    `json:"status"`
	Version        string    `json:"version,omitempty"`
	Installed      bool      `json:"installed"`
	Profiles       []Profile `json:"profiles"`
	currentProfile string
}

func (r Runtime) DefaultProfile() string {
	if len(r.Profiles) == 1 {
		return r.Profiles[0].ID
	}
	for _, profile := range r.Profiles {
		if profile.ID == r.currentProfile {
			return profile.ID
		}
	}
	return ""
}

var versionLine = regexp.MustCompile(`(?m)^Version:[ \t]+v?(\d+)\.(\d+)\.(\d+)[ \t\r]*$`)
var profileID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}:[A-Za-z0-9_.@-]{1,128}$`)

func ValidProfile(id string) bool { return profileID.MatchString(id) }

func binaryName() string {
	if runtime.GOOS == "windows" {
		return "dws.exe"
	}
	return "dws"
}

func (a *App) binary() string {
	search := os.Getenv("PATH")
	if a.Path != nil {
		search = a.Path()
	}
	for _, dir := range append([]string{a.Dir}, filepath.SplitList(search)...) {
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, binaryName())
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0111 != 0) {
			return candidate
		}
	}
	return ""
}

func version(ctx context.Context, binary string) (string, bool) {
	raw, err := output(ctx, binary, "version")
	parts := versionLine.FindStringSubmatch(string(raw))
	if err != nil || parts == nil {
		return "", false
	}
	major, _ := strconv.Atoi(parts[1])
	minor, _ := strconv.Atoi(parts[2])
	patch, _ := strconv.Atoi(parts[3])
	return strings.Join(parts[1:], "."), major == 1 && (minor > 0 || patch >= 65)
}

func (a *App) Status(ctx context.Context) (Runtime, error) {
	result := Runtime{Status: "missing", Profiles: []Profile{}}
	binary := a.binary()
	if binary == "" {
		return result, nil
	}
	var compatible bool
	result.Version, compatible = version(ctx, binary)
	if !compatible {
		result.Status = "incompatible"
		return result, nil
	}
	result.Status = "ready"
	var profiles struct {
		Success        bool
		CurrentProfile string
		Profiles       []struct {
			Profile
			CorpID string
			UserID string
			Status string
		}
	}
	raw, err := output(ctx, binary, "profile", "list", "--format=json")
	if err != nil || json.Unmarshal(raw, &profiles) != nil || !profiles.Success {
		return result, errors.New("DingTalk accounts could not be loaded.")
	}
	for _, p := range profiles.Profiles {
		if (p.Status == "active" || p.Status == "refreshable") && ValidProfile(p.ID) && p.ID == p.CorpID+":"+p.UserID {
			result.Profiles = append(result.Profiles, p.Profile)
		}
	}
	result.currentProfile = profiles.CurrentProfile
	return result, nil
}

func (a *App) Login(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	binary := a.binary()
	if _, ok := version(ctx, binary); !ok {
		return errors.New("A compatible DWS installation is required.")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "auth", "login")
	cmd.WaitDelay = time.Second
	if cmd.Run() != nil {
		return errors.New("DingTalk sign-in did not complete.")
	}
	return nil
}

func (a *App) Prepare(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if binary := a.binary(); binary != "" {
		if _, ok := version(ctx, binary); !ok {
			return errors.New("The installed DWS is incompatible. Use DWS 1.0.65 or later in the 1.x series.")
		}
		return nil
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	digest := releaseDigests[platform]
	if digest == "" {
		return errors.New("The DWS release is unavailable for this device.")
	}
	extension := ".tar.gz"
	if runtime.GOOS == "windows" {
		extension = ".zip"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	url := "https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli/releases/download/" + release + "/dws-" + platform + extension
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("Could not download DWS from its official release.")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New("Could not download DWS from its official release.")
	}
	archive, err := io.ReadAll(io.LimitReader(response.Body, binaryLimit+1))
	if err != nil || len(archive) > binaryLimit || fmt.Sprintf("%x", sha256.Sum256(archive)) != digest {
		return errors.New("The DWS release archive could not be verified.")
	}
	if err := os.MkdirAll(a.Dir, 0700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(a.Dir, ".install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	file := filepath.Join(staging, binaryName())
	if err := extractBinary(archive, extension, file); err != nil {
		return err
	}
	if installed, ok := version(ctx, file); !ok || "v"+installed != release {
		return errors.New("The downloaded DWS binary did not report the expected version.")
	}
	return os.Rename(file, filepath.Join(a.Dir, binaryName()))
}

func extractBinary(data []byte, extension, destination string) error {
	write := func(r io.Reader, size int64) error {
		if size <= 0 || size > binaryLimit {
			return errors.New("Unexpected DWS binary size.")
		}
		file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
		if err != nil {
			return err
		}
		_, err = io.CopyN(file, r, size)
		return errors.Join(err, file.Close())
	}
	if extension == ".zip" {
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return err
		}
		for _, f := range archive.File {
			if path.Base(f.Name) == binaryName() && f.Mode().IsRegular() {
				r, err := f.Open()
				if err != nil {
					return err
				}
				defer r.Close()
				return write(r, int64(f.UncompressedSize64))
			}
		}
	} else {
		stream, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return err
		}
		defer stream.Close()
		archive := tar.NewReader(io.LimitReader(stream, 2*binaryLimit))
		for {
			h, err := archive.Next()
			if err != nil {
				break
			}
			if h.Typeflag == tar.TypeReg && path.Base(h.Name) == binaryName() {
				return write(archive, h.Size)
			}
		}
	}
	return errors.New("DWS executable missing from the release archive.")
}

func output(ctx context.Context, binary string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.WaitDelay = time.Second
	var buffer boundedBuffer
	cmd.Stdout = &buffer
	err := cmd.Run()
	return buffer.Bytes(), err
}

type boundedBuffer struct{ bytes.Buffer }

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 1<<20 {
		return 0, errors.New("Unexpectedly large DWS response.")
	}
	return b.Buffer.Write(p)
}
