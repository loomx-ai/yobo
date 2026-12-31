package engine

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	stdhash "hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed agent_releases.json
var releaseData []byte

type agentRelease struct{ URL, SHA256, Path string }

var agentReleases map[string]map[string]agentRelease

func init() {
	if err := json.Unmarshal(releaseData, &agentReleases); err != nil {
		panic(err)
	}
	// Windows on Arm can run the x64 builds of these two tools.
	for _, name := range []string{"kiro", "goose"} {
		agentReleases[name]["windows/arm64"] = agentReleases[name]["windows/amd64"]
	}
}

var cursorDigests = map[string]string{
	"darwin/arm64":  "b1bccb9e73f40edaf68e7c93fec7a683d3527e0fd02060cc1e77a38459270971",
	"darwin/x64":    "97e32b10a3f004e13444ce7e66d3c153488253019f26f95a330e96bfb9c8c150",
	"linux/arm64":   "6fb4e18801d175ed286fbcaf8fe184f0817ecb9bc39ed621e50eb335be82aa38",
	"linux/x64":     "64a6693919b85003f8af5da9485cd2e6ab1c1ded45f8ba72fa29eee65bebcf56",
	"windows/x64":   "6d4736d951af8862bb473a6cc1301a845c7b3f73a48a7f4dc284088cba429989",
	"windows/arm64": "4960e7961af1918867ec59b2cf883a17cf6e2c3763dee0b730d7f69788f8b506",
}

var grokDigests = map[string]string{
	"macos-aarch64":       "0a819a8818d0fa17c3bba861eb733e4d92998730af2c786bd9e616bd8501fd39",
	"macos-x86_64":        "0453c9648c78f7a2086efa285fe753661580801bbd5cf315abc6647baf565285",
	"linux-aarch64":       "2c57d898e74b9fb4628ed68cae197c8d7bf791414f3b3e541bb082f454167296",
	"linux-x86_64":        "a13cf78925562bfd98517f272675d735f6881b4983ca40862bc89dee8f9e87f3",
	"windows-aarch64.exe": "07396b3e4d3b6796c2f32a4cb6f802454b0aae78e04283fb9325f06e35b743e9",
	"windows-x86_64.exe":  "6f6a4f4ecf60f426ebfdc92591b5dbdcb252430b3a52455b986bcfdc29b58d93",
}

var antigravityDigests = map[string]string{
	"darwin_arm64":  "664171a394974cad3fe068cc7bb3b3885afe2e4faf3bb65f1f3c296b9d2d764a984d763c5d7920ad107ebd30a49f9fe58761222b8d0d5bc9c38315f2eb69af4c",
	"darwin_amd64":  "88f5fd32f372ec3e2dff68422e1348b72e645546c633e53828d42b2741ebdd8e6d4d16bd8e2907909337c3f6345aa9b96dadc840b4796867f7d5f292e9e651ea",
	"linux_arm64":   "cadbc20a94043e7fd7d0c5441bdb98f8545171e8f9aa4f6cd68656278e12d6a9b1853928e26e334133bd6f0ecf25aaa74622f2f76960ee92f308c342e648e900",
	"linux_amd64":   "c094bc26f28e5fe1808ad9dc68362cb1e3d3baa02ddbc7431da85aee76a240887556cb34f412810cc953851b32e5cb9667013795d574b1bcfbb637c89f49c96a",
	"windows_arm64": "6c1cf8ff0cc304cf70dab97436275a5b61cf8b1d4caca8a943780278c897633c42bf29b19435b586a0dcd821ca941d963fbb5c8d96ab89cba927047c14eb3b48",
	"windows_amd64": "d523075eb4d32d77123586ede7f22d1d806977f969ce946b13233463a182ac24a8530e1c5e320192fb5db1845870a292454eca1788b095656fd32d7af5026f1b",
}

func agentDownload(ctx context.Context, url string) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) >= 5 || next.URL.Scheme != "https" || next.URL.User != nil {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, errors.New("Agent download failed.")
	}
	return response.Body, nil
}

func downloadNativeAgent(ctx context.Context, dir, engine string) error {
	version := installVersions[engine]
	arch := map[string]string{"arm64": "arm64", "amd64": "x64"}[runtime.GOARCH]
	system := runtime.GOOS
	if arch == "" || (system != "darwin" && system != "windows" && system != "linux") {
		return errors.New("Unsupported processor architecture.")
	}
	var url, expected string
	var digest stdhash.Hash = sha256.New()
	switch engine {
	case "grok":
		if system == "darwin" {
			system = "macos"
		}
		target := system + "-" + map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[runtime.GOARCH]
		if system == "windows" {
			target += ".exe"
		}
		url = "https://x.ai/cli/grok-" + version + "-" + target
		expected = grokDigests[target]
	case "antigravity":
		digest = sha512.New()
		expected = antigravityDigests[system+"_"+runtime.GOARCH]
		target := system + "-" + map[string]string{"arm64": "arm", "amd64": "x64"}[runtime.GOARCH]
		filename := "cli_" + strings.Replace(system, "darwin", "mac", 1) + "_" + arch + ".tar.gz"
		if system == "windows" {
			filename = "cli_windows_" + arch + ".exe"
		}
		url = "https://storage.googleapis.com/antigravity-public/antigravity-cli/" + version + "-5246849309868032/" + target + "/" + filename
	case "cursor":
		filename := "agent-cli-package.tar.gz"
		if system == "windows" {
			filename = "agent-cli-package.zip"
		}
		url = "https://downloads.cursor.com/lab/" + version + "/" + system + "/" + arch + "/" + filename
		expected = cursorDigests[system+"/"+arch]
	case "hermes":
		url = "https://codeload.github.com/NousResearch/hermes-agent/tar.gz/refs/tags/v" + version
		expected = "286541abb2def8b508cc7b0e795efe30412b5e907cb4fb608f2a2d6c79ec908e"
	default:
		release, ok := agentReleases[engine][system+"/"+runtime.GOARCH]
		if !ok {
			return errors.New("No release for this platform.")
		}
		url, expected = release.URL, release.SHA256
	}
	if len(expected) != digest.Size()*2 {
		return errors.New("Invalid agent checksum.")
	}
	file, err := os.CreateTemp(dir, "download-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	const limit = 1 << 30
	var size int64
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := file.Truncate(0); err != nil {
			return err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		digest.Reset()
		payload, fetchErr := agentDownload(ctx, url)
		if fetchErr != nil {
			return fetchErr
		}
		size, err = io.Copy(io.MultiWriter(digest, file), io.LimitReader(payload, limit+1))
		payload.Close()
		if err == nil {
			break
		}
	}
	if err != nil {
		return err
	}
	if size > limit || hex.EncodeToString(digest.Sum(nil)) != expected {
		return errors.New("Agent download integrity verification failed.")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	path := managedExecutable(dir, engine)
	prefix := ""
	if engine == "cursor" {
		dir, prefix = filepath.Dir(path), "dist-package/"
	}
	if engine == "hermes" {
		dir, prefix = filepath.Join(dir, "src"), "hermes-agent-"+version+"/"
	}
	switch {
	case strings.HasSuffix(url, ".msi"):
		if err := file.Close(); err != nil {
			return err
		}
		return extractKiro(ctx, dir, file.Name(), path)
	case strings.HasSuffix(url, ".zip"):
		return unpackZip(ctx, file, size, dir, prefix)
	case strings.HasSuffix(url, ".tar.gz"), strings.HasSuffix(url, ".tar.bz2"), engine == "hermes":
		var reader io.Reader
		if strings.HasSuffix(url, ".tar.bz2") {
			reader = bzip2.NewReader(file)
		} else {
			gz, err := gzip.NewReader(file)
			if err != nil {
				return err
			}
			defer gz.Close()
			reader = gz
		}
		archive := tar.NewReader(reader)
		remaining := int64(2 << 30)
		for {
			header, err := archive.Next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			if header.Typeflag != tar.TypeReg {
				continue
			}
			dest := path
			name := strings.TrimPrefix(header.Name, "./")
			if engine == "antigravity" {
				if name != "antigravity" {
					continue
				}
			} else {
				rel, ok := strings.CutPrefix(name, prefix)
				if !ok || !filepath.IsLocal(rel) {
					return errors.New("Invalid path in the runtime archive.")
				}
				dest = filepath.Join(dir, rel)
			}
			remaining -= header.Size
			if remaining < 0 {
				return errors.New("Agent archive is too large.")
			}
			if err := writeAgentFile(ctx, dest, archive, header.Size, header.Mode&0111 != 0 || engine == "antigravity"); err != nil {
				return err
			}
		}
	default:
		return writeAgentFile(ctx, path, file, size, true)
	}
}

func unpackZip(ctx context.Context, file io.ReaderAt, size int64, dir, prefix string) error {
	archive, err := zip.NewReader(file, size)
	if err != nil {
		return err
	}
	remaining := uint64(2 << 30)
	for _, entry := range archive.File {
		if !entry.Mode().IsRegular() {
			continue
		}
		rel, ok := strings.CutPrefix(entry.Name, prefix)
		if !ok || !filepath.IsLocal(rel) || entry.UncompressedSize64 > remaining {
			return errors.New("Invalid path in the runtime archive.")
		}
		remaining -= entry.UncompressedSize64
		data, err := entry.Open()
		if err != nil {
			return err
		}
		err = writeAgentFile(ctx, filepath.Join(dir, rel), data, int64(entry.UncompressedSize64), true)
		data.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func writeAgentFile(ctx context.Context, path string, data io.Reader, size int64, executable bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if executable {
		mode = 0700
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	count, err := io.Copy(file, contextReader{ctx: ctx, reader: io.LimitReader(data, size+1)})
	closeErr := file.Close()
	if err != nil || count != size {
		return errors.New("Could not extract the agent archive.")
	}
	return closeErr
}

// Windows Installer's administrative image extracts the signed payload
// into staging without registering a machine-wide application.
func extractKiro(ctx context.Context, dir, download, path string) error {
	msi := filepath.Join(dir, "kiro.msi")
	if err := os.Rename(download, msi); err != nil {
		return err
	}
	defer os.Remove(msi)
	image := filepath.Join(dir, "image")
	defer os.RemoveAll(image)
	root := os.Getenv("SystemRoot")
	if !filepath.IsAbs(root) {
		return errors.New("Missing Windows system directory.")
	}
	cmd := runtimeCommand(ctx, filepath.Join(root, "System32", "msiexec.exe"), "/a", msi, "/qn", "/norestart", "TARGETDIR="+image)
	if err := cmd.Run(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return filepath.WalkDir(image, func(src string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() && strings.EqualFold(entry.Name(), "kiro-cli.exe") {
			if err := os.Rename(src, path); err != nil {
				return err
			}
			return filepath.SkipAll
		}
		return ctx.Err()
	})
}
