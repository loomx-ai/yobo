package engine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"yobo/server/internal/process"
	"yobo/server/internal/secrets"
	"yobo/server/internal/telemetry"
)

// Paths contains only executable overrides; application settings stay with the caller.
type Paths struct {
	CodexPath       string
	DeepSeekPath    string
	QoderPath       string
	AntigravityPath string
	OpencodePath    string
	ACPPaths        map[string]string
}

func (p Paths) Equal(other Paths) bool {
	return p.CodexPath == other.CodexPath && p.DeepSeekPath == other.DeepSeekPath &&
		p.QoderPath == other.QoderPath && p.AntigravityPath == other.AntigravityPath &&
		p.OpencodePath == other.OpencodePath && maps.Equal(p.ACPPaths, other.ACPPaths)
}

func (p Paths) path(engine string) string {
	switch engine {
	case "codex":
		return p.CodexPath
	case "deepseek":
		return p.DeepSeekPath
	case "qoder":
		return p.QoderPath
	case "antigravity":
		return p.AntigravityPath
	case "opencode":
		return p.OpencodePath
	}
	return p.ACPPaths[engine]
}

func Supported(name string) bool { return executables[name] != "" }

func SupportsInstall(name string) bool {
	return installVersions[name] != ""
}

type RuntimeInfo struct {
	SupportsApprovalModes bool   `json:"supportsApprovalModes,omitempty"`
	Engine                string `json:"engine"`
	Status                string `json:"status"`
	Path                  string `json:"path"`
	Version               string `json:"version"`
	Error                 string `json:"error,omitempty"`
	Progress              string `json:"progress,omitempty"`
	Authenticated         bool   `json:"authenticated"`
	Account               string `json:"account,omitempty"`
	AuthMode              string `json:"authMode"`
	CredentialRevision    uint64 `json:"credentialRevision,omitempty"`
	DefaultModel          string `json:"defaultModel,omitempty"`
}
type RuntimeManager struct {
	mu              sync.Mutex
	ctx             context.Context
	cancel          context.CancelFunc
	dir             string
	entries         map[string]RuntimeInfo
	modelCatalogs   map[string][]ModelOption
	installing      map[string]context.CancelFunc
	logins          map[string]bool
	agentKeys       map[string]string
	agentRevisions  map[string]uint64
	credentialStore secrets.Store
	key             string
	keyRevision     uint64
	closed          bool
	detection       *Detection
	latestDetection *Detection
	detectPaths     Paths
	detectCancel    context.CancelFunc
	workWG          sync.WaitGroup
	unsupported     map[string]string
}

// Detection is one accepted runtime scan. Wait returns nil after the scan has
// published its results, or context.Canceled if a newer request or Close stops it.
// Individual runtime failures remain available through Infos.
type Detection struct {
	done        chan struct{}
	err         error
	keyRevision uint64
}

func (d *Detection) Wait(ctx context.Context) error {
	select {
	case <-d.done:
		return d.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

var installVersions = map[string]string{
	"codex": "0.166.0", "deepseek": "0.2.1-rc.5", "qoder": "1.1.50", "claude": "0.120.1",
	"opencode": "2.6.7", "antigravity": "1.6.6", "cursor": "2026.12.29-c9d2c23", "grok": "1.0.122",
	"gemini": "0.74.1", "copilot": "1.0.129", "kimi": "2.12.0", "minimax": "0.9.4",
	"codebuddy": "2.192.0", "qwen": "0.35.0", "mimo": "0.1.18",
	"auggie": "1.3.1", "cline": "3.0.77", "devin": "3000.18.13", "droid": "1.44.1",
	"goose": "1.64.0", "hermes": "1.1.2", "kilo": "7.11.3", "kiro": "3.14.0", "muse": "1.5.5",
	"omp": "19.9.1", "opencode2": "2.6.7", "pi": "0.3.6", "qoder-cn": "1.2.9", "zcode": "0.120.6",
}
var executables = map[string]string{"codex": "codex", "deepseek": "dsh", "qoder": "qodercli", "antigravity": "agy", "opencode": "opencode"}
var engines = []string{"codex", "deepseek", "qoder", "antigravity", "opencode"}

func NewRuntimes(dir string) *RuntimeManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &RuntimeManager{
		ctx: ctx, cancel: cancel, dir: dir, entries: map[string]RuntimeInfo{}, installing: map[string]context.CancelFunc{},
		logins: map[string]bool{}, key: os.Getenv("DEEPSEEK_API_KEY"), unsupported: map[string]string{},
		agentKeys: map[string]string{}, agentRevisions: map[string]uint64{}, credentialStore: secrets.Keyring{Service: "ai.loomx.yobo.agents." + hash(dir)},
	}
}

func lookup(name string) string {
	return lookupInPath(name, pathEnv())
}

func runtimeExecutable(engine, explicit, searchPath string, applicationDirs []string) string {
	if explicit != "" {
		return explicitExecutable(explicit, searchPath)
	}
	if profile, ok := externalAgents[engine]; ok {
		return profile.executable(searchPath)
	}
	if engine == "codex" {
		for _, app := range []string{"ChatGPT.app", "Codex.app"} {
			for _, dir := range applicationDirs {
				resources := filepath.Join(dir, app, "Contents", "Resources")
				bundled := []string{filepath.Join(resources, "codex-cli", "CodexCLI.app", "Contents", "MacOS"), resources}
				if p := lookupInPath("codex", strings.Join(bundled, string(os.PathListSeparator))); p != "" {
					return p
				}
			}
		}
	}
	if engine == "qoder" {
		if p := lookupInPath("qoder", searchPath); p != "" {
			return p
		}
	}
	return lookupInPath(executables[engine], searchPath)
}

// Probe checks an installed runtime without starting the installer or changing its settings.
func (m *RuntimeManager) Probe(ctx context.Context, name, explicit string) RuntimeInfo {
	if !Supported(name) {
		return RuntimeInfo{Engine: name, Status: "missing"}
	}
	return m.find(ctx, name, explicit)
}

func (m *RuntimeManager) find(parent context.Context, engine, explicit string) RuntimeInfo {
	info := RuntimeInfo{Engine: engine, Status: "missing"}
	var applicationDirs []string
	if runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		applicationDirs = []string{"/Applications", filepath.Join(home, "Applications")}
	}
	p := runtimeExecutable(engine, explicit, pathEnv(), applicationDirs)
	if explicit == "" && SupportsInstall(engine) {
		candidate := managedExecutable(filepath.Join(m.dir, engine), engine)
		if _, e := os.Stat(candidate); e == nil {
			p = candidate
		}
	}
	if p == "" {
		return info
	}
	info.Path = p
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	searchPath := m.Path()
	_, external := externalAgents[engine]
	if engine == "deepseek" || external {
		searchPath = deepseekPath(p, searchPath)
	}
	info.Version, info.Error = runtimeVersion(ctx, p, searchPath, externalAgents[engine].Env...)
	if info.Error != "" {
		info.Status = "failed"
		return info
	}
	if engine == "antigravity" {
		return probeAntigravity(parent, searchPath, info)
	}
	info.Status = "ready"
	if engine == "codex" {
		cmd := runtimeCommand(ctx, p, "login", "status")
		cmd.Env = append(os.Environ(), "PATH="+m.Path())
		info.Authenticated = cmd.Run() == nil
	} else if engine == "qoder" || engine == "qoder-cn" {
		if engine == "qoder-cn" {
			info.AuthMode = "cli"
		}
		cmd := runtimeCommand(ctx, p, "status", "-o", "json")
		cmd.Env = append(os.Environ(), "PATH="+searchPath)
		out, err := cmd.Output()
		var status struct {
			LoggedIn bool `json:"logged_in"`
		}
		info.Authenticated = err == nil && json.Unmarshal(out, &status) == nil && status.LoggedIn
	} else if external {
		info.Version, _, _ = strings.Cut(info.Version, "\n")
		info.Version = strings.TrimSpace(info.Version)
		info.AuthMode = "cli"
		if engine == "claude" {
			return probeClaude(ctx, searchPath, info)
		}
		return m.probeExternal(parent, searchPath, info)
	} else if engine == "opencode" {
		// Only V2 is driven. Anything else is reported, never attempted.
		info.Version = opencodeVersionNumber.FindString(info.Version)
		info.Authenticated = true
		if !strings.HasPrefix(info.Version, "2.") {
			info.Status = "unsupported"
			info.Error = "OpenCode V2 is required. Install the current OpenCode and try again."
		}
		m.mu.Lock()
		reason := m.unsupported[p+"\x00"+info.Version]
		m.mu.Unlock()
		if info.Status == "ready" && reason != "" {
			info.Status, info.Error = "unsupported", reason
		}
		if info.Status == "ready" {
			info = m.probeOpenCode(ctx, searchPath, info)
		}
	} else {
		m.mu.Lock()
		info.Authenticated = m.key != ""
		info.CredentialRevision = m.keyRevision
		m.mu.Unlock()
		if info.Authenticated {
			info.AuthMode = "api_key"
		} else {
			info.AuthMode = deepseekCredentialMode(ctx, p, m.Path())
			info.Authenticated = info.AuthMode != ""
		}
	}
	if !info.Authenticated {
		info.Status = "authentication_required"
	}
	return info
}

func runtimeVersion(ctx context.Context, path, searchPath string, env ...string) (string, string) {
	cmd := runtimeCommand(ctx, path, "--version")
	cmd.Env = append(os.Environ(), "PATH="+searchPath)
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr boundedBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", "Unable to start the runtime. Check its path and try again."
	}
	version := strings.TrimSpace(stdout.String())
	if version == "" {
		version = strings.TrimSpace(stderr.String())
		if end := strings.IndexAny(version, "\r\n"); end >= 0 {
			version = strings.TrimSpace(version[:end])
		}
	}
	if version == "" {
		return "", "The runtime returned no version information. Check its path and try again."
	}
	return version, ""
}

// Path returns the PATH environment value for native engines and local commands.
func (m *RuntimeManager) Path() string {
	return strings.Join([]string{filepath.Join(m.dir, "node24/bin"), filepath.Join(m.dir, "node/bin"), pathEnv()}, string(os.PathListSeparator))
}

// Node-based installations such as nvm keep their compatible Node beside dsh.
// Select it only for the child process, preserving the caller's PATH otherwise.
func deepseekPath(executable, searchPath string) string {
	installation := func(path string) string {
		dir, err := filepath.Abs(nodeDirectory(path))
		if err == nil && executableFile(filepath.Join(dir, executableName("node"))) {
			return dir + string(os.PathListSeparator) + searchPath
		}
		return ""
	}
	if path := installation(executable); path != "" {
		return path
	}
	if real, err := filepath.EvalSymlinks(executable); err == nil && real != executable {
		if path := installation(real); path != "" {
			return path
		}
	}
	return searchPath
}

// Detect accepts a request before returning and runs it asynchronously. A newer
// request cancels the previous scan; identical in-flight requests share a scan.
// Callers must not wrap Detect in a goroutine, which would reorder acceptance.
func (m *RuntimeManager) Detect(settings Paths) *Detection {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.detectLocked(settings, true)
}

// The caller holds mu so accepting a post-install scan cannot reorder a newer
// configured path. Installation success must rescan even if a scan is pending.
func (m *RuntimeManager) detectLocked(settings Paths, coalesce bool) *Detection {
	if m.closed {
		d := &Detection{done: make(chan struct{}), err: context.Canceled}
		close(d.done)
		return d
	}
	if coalesce && m.detection != nil && settings.Equal(m.detectPaths) && m.detection.keyRevision == m.keyRevision {
		return m.detection
	}
	if m.detectCancel != nil {
		m.detectCancel()
	}
	for name, info := range m.entries {
		if settings.path(name) != m.detectPaths.path(name) {
			delete(m.entries, name)
		} else if info.Status != "installing" && m.installing[name] == nil && !m.logins[name] {
			info.Progress = "Detecting"
			m.entries[name] = info
		}
	}
	ctx, cancel := context.WithCancel(m.ctx)
	d := &Detection{done: make(chan struct{}), keyRevision: m.keyRevision}
	m.detection, m.detectPaths, m.detectCancel = d, settings, cancel
	m.latestDetection = d
	m.modelCatalogs = nil
	m.workWG.Add(1)
	go func() {
		defer m.workWG.Done()
		m.detect(ctx, settings, d)
		m.mu.Lock()
		if m.detection == d {
			m.detection, m.detectCancel = nil, nil
		}
		d.err = ctx.Err()
		close(d.done)
		m.mu.Unlock()
		cancel()
	}()
	return d
}

// LatestDetection lets an initialization observer follow replacement scans
// without starting another scan or preventing settings and credentials updates.
func (m *RuntimeManager) LatestDetection() *Detection {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.latestDetection
}

// Close cancels and joins all detection and installation work, including
// subprocesses, downloads, and temporary-directory cleanup.
func (m *RuntimeManager) Close() {
	m.mu.Lock()
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	m.workWG.Wait()
}

func (m *RuntimeManager) detect(ctx context.Context, settings Paths, request *Detection) {
	var workers sync.WaitGroup
	slots := make(chan struct{}, 3)
	for _, engine := range engines {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		workers.Go(func() {
			defer func() { <-slots }()
			explicit := settings.path(engine)
			m.mu.Lock()
			busy := m.installing[engine] != nil && explicit == "" || m.logins[engine] && m.entries[engine].Path != ""
			before := m.entries[engine]
			m.mu.Unlock()
			if busy || ctx.Err() != nil {
				return
			}
			info := m.find(ctx, engine, explicit)
			m.mu.Lock()
			if m.closed || m.detection != request || ctx.Err() != nil || m.installing[engine] != nil && explicit == "" || m.entries[engine] != before {
				m.mu.Unlock()
				return
			}
			m.entries[engine] = info
			m.mu.Unlock()
			telemetry.Probe(engine, info.Status, info.Authenticated)
		})
	}
	workers.Wait()
	if ctx.Err() == nil {
		m.ReportReadiness()
	}
}

func (m *RuntimeManager) ReportReadiness() {
	if !telemetry.Enabled() {
		return
	}
	var statuses []string
	for _, info := range m.Infos() {
		status := info.Status
		if status == "ready" && !info.Authenticated {
			status = "authentication_required"
		}
		statuses = append(statuses, status)
	}
	telemetry.Scan(statuses)
}

func runtimeCommand(ctx context.Context, executable string, args ...string) *process.Command {
	cmd := manageCLI(exec.CommandContext(ctx, executable, args...))
	// Probes and installers do not depend on a project working directory. The
	// caller's cwd may have been removed, so start beside the located executable.
	// Resolve relative paths before changing Dir to preserve their meaning.
	if absolute, err := filepath.Abs(cmd.Path); err == nil && cmd.Path != "" {
		cmd.Path = absolute
		cmd.Dir = filepath.Dir(absolute)
	}
	cmd.WaitDelay = 250 * time.Millisecond
	return cmd
}

func (m *RuntimeManager) Infos() []RuntimeInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []RuntimeInfo{}
	for _, e := range engines {
		i, ok := m.entries[e]
		if !ok {
			i = RuntimeInfo{Engine: e, Status: "detecting"}
		}
		i.SupportsApprovalModes = SupportsApprovalModes(e)
		out = append(out, i)
	}
	return out
}
func (m *RuntimeManager) Get(engine string) (RuntimeInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := m.entries[engine]
	if info.Status != "ready" {
		return info, fmt.Errorf("%s is not ready (%s). Complete setup and authentication in Settings.", engine, info.Status)
	}
	return info, nil
}
func (m *RuntimeManager) credential() string { m.mu.Lock(); defer m.mu.Unlock(); return m.key }

// MarkUnsupported records an installation whose API cannot be driven. The
// verdict stays with that executable and version across later detections.
func (m *RuntimeManager) MarkUnsupported(engine, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	i := m.entries[engine]
	i.Status, i.Error = "unsupported", reason
	m.entries[engine] = i
	if i.Path != "" {
		m.unsupported[i.Path+"\x00"+i.Version] = reason
	}
}
func (m *RuntimeManager) SetKey(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	if key != m.key {
		m.keyRevision++
		if m.detectCancel != nil {
			m.detectCancel()
		}
	}
	m.key = key
	if i, ok := m.entries["deepseek"]; ok && (i.Status == "ready" || i.Status == "authentication_required") {
		i.Authenticated = key != ""
		i.CredentialRevision = m.keyRevision
		i.Status = "ready"
		if key == "" {
			i.Status = "authentication_required"
		}
		m.entries["deepseek"] = i
	}
}

func (m *RuntimeManager) CancelInstall(engine string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cancel := m.installing[engine]; cancel != nil {
		cancel()
	}
}

func (m *RuntimeManager) Install(engine string) {
	if !SupportsInstall(engine) {
		return
	}
	m.mu.Lock()
	if m.closed || m.installing[engine] != nil || m.logins[engine] {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.installing[engine] = cancel
	telemetry.Count("runtime", telemetry.Engine(engine), "install_started")
	telemetry.Count("setup", "", "install_started")
	if m.detectPaths.path(engine) == "" {
		m.entries[engine] = RuntimeInfo{Engine: engine, Status: "installing", Progress: fmt.Sprintf("Preparing pinned version %s", installVersions[engine])}
	}
	m.workWG.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.workWG.Done()
		defer cancel()
		e := m.install(ctx, engine)
		if e == nil {
			telemetry.Count("runtime", telemetry.Engine(engine), "install_ok")
			telemetry.Count("setup", "", "install_completed")
		} else if ctx.Err() == nil {
			telemetry.Count("runtime", telemetry.Engine(engine), "install_failed")
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.installing, engine)
		if m.closed {
			return
		}
		if e == nil || ctx.Err() != nil {
			if ctx.Err() != nil && m.entries[engine].Status == "installing" {
				delete(m.entries, engine)
			}
			m.detectLocked(m.detectPaths, false)
		} else if m.entries[engine].Status == "installing" {
			m.entries[engine] = RuntimeInfo{Engine: engine, Status: "failed", Error: "Could not install the agent. Check your network and try again."}
		}
	}()
}

var nodeInstallGate = make(chan struct{}, 1)

func (m *RuntimeManager) install(parent context.Context, engine string) error {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if e := os.MkdirAll(m.dir, 0700); e != nil {
		return e
	}
	if engine == "qoder" {
		return m.installQoder(ctx)
	}
	temp, e := os.MkdirTemp(m.dir, "install-"+engine+"-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(temp)
	switch engine {
	case "hermes":
		e = m.installHermes(ctx, temp)
	case "antigravity", "grok", "cursor", "devin", "kiro", "omp", "goose", "muse":
		e = downloadNativeAgent(ctx, temp, engine)
	default:
		e = m.installNPM(ctx, temp, engine)
	}
	if e != nil {
		return e
	}
	path := managedExecutable(temp, engine)
	verify, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	version, failure := runtimeVersion(verify, path, deepseekPath(path, m.Path()), externalAgents[engine].Env...)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if failure != "" || !matchesVersion(version, installVersions[engine]) {
		return errors.New("The installed runtime failed version verification.")
	}
	return m.activateRuntime(ctx, temp, engine)
}

func matchesVersion(output, version string) bool {
	for _, field := range strings.Fields(output) {
		if strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(field, "omp/"), "v"), ".") == version {
			return true
		}
	}
	return false
}

func (m *RuntimeManager) nodeSupported(parent context.Context, engine string) bool {
	node := lookupInPath("node", m.Path())
	if node == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	version, err := runtimeCommand(ctx, node, "--version").Output()
	major, rest, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(string(version)), "v"), ".")
	number, parseErr := strconv.Atoi(major)
	minor, _, _ := strings.Cut(rest, ".")
	release, _ := strconv.Atoi(minor)
	if err != nil || parseErr != nil {
		return false
	}
	switch engine {
	case "kimi", "zcode":
		return number > 24 || number == 24 && release >= 15
	case "minimax", "pi", "auggie":
		return number == 22 && release >= 19 || number >= 24 && number < 27
	default:
		return number >= 22
	}
}

func (m *RuntimeManager) installNPM(ctx context.Context, temp, engine string) error {
	pkg := map[string]string{"codex": "@openai/codex", "deepseek": "@deepseek-ai/dsh", "opencode": "@opencode/cli"}[engine]
	if pkg == "" {
		pkg = externalAgents[engine].NPMPackage
	}
	if pkg == "" {
		return errors.New("Unsupported engine.")
	}
	npm := lookupInPath("npm", m.Path())
	if npm == "" || !m.nodeSupported(ctx, engine) {
		if err := m.prepareNode(ctx); err != nil {
			return err
		}
		npm = lookupInPath("npm", m.Path())
		if npm == "" {
			return errors.New("Node.js is required for this runtime")
		}
	}
	if runtime.GOOS == "windows" {
		node := filepath.Join(m.dir, "node24", "bin", "node.exe")
		if executableFile(node) {
			if err := os.Link(node, filepath.Join(temp, "node.exe")); err != nil {
				return err
			}
		}
	}
	args := []string{"install", "--prefix", temp, "--no-audit", "--no-fund", pkg + "@" + installVersions[engine]}
	switch engine {
	case "pi":
		args = append(args, "@earendil-works/pi-coding-agent@1.12.0")
	case "zcode":
		args = append(args, "zcode-app-cli@4.2.1-57")
	}
	cmd := runtimeCommand(ctx, npm, args...)
	cmd.Env = append(os.Environ(), "PATH="+m.Path())
	b := &boundedBuffer{}
	cmd.Stdout = b
	cmd.Stderr = b
	if e := cmd.Run(); e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("Download or installation failed: %w. Check your network and try again.", e)
	}
	return nil
}

func managedExecutable(dir, engine string) string {
	if release, ok := agentReleases[engine]; ok {
		path := release[runtime.GOOS+"/"+runtime.GOARCH].Path
		if path == "" {
			return ""
		}
		return filepath.Join(dir, path)
	}
	switch engine {
	case "hermes":
		return filepath.Join(dir, "venv", pythonBin(), executableName("hermes"))
	case "cline":
		// The package can remove its npm link during postinstall.
		return filepath.Join(dir, "node_modules", "cline", "bin", "cline")
	}
	if runtime.GOOS == "windows" && engine == "cursor" {
		return filepath.Join(dir, "bin", "index.js")
	}
	if engine == "qoder" || engine == "grok" || engine == "cursor" || engine == "antigravity" {
		return filepath.Join(dir, "bin", executableName(executables[engine]))
	}
	bin := filepath.Join(dir, "node_modules/.bin")
	if runtime.GOOS == "windows" {
		if path := lookupInPath(executables[engine], bin); path != "" {
			return path
		}
	}
	return filepath.Join(bin, executableName(executables[engine]))
}

// Activation is a short commit under the lifecycle lock. Close prevents a new
// commit from starting; a commit already in progress finishes before Close.
// Destinations are always inside the app-private runtime directory.
func (m *RuntimeManager) activateRuntime(ctx context.Context, temp, engine string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dest := filepath.Join(m.dir, engine)
	backup := dest + ".old"
	_ = os.RemoveAll(backup)
	if _, e := os.Stat(dest); e == nil {
		if e = os.Rename(dest, backup); e != nil {
			return e
		}
	}
	if e := os.Rename(temp, dest); e != nil {
		_ = os.Rename(backup, dest)
		return e
	}
	_ = os.RemoveAll(backup)
	return nil
}

func (m *RuntimeManager) prepareNode(ctx context.Context) error {
	select {
	case nodeInstallGate <- struct{}{}:
		defer func() { <-nodeInstallGate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dest := filepath.Join(m.dir, "node24")
	if lookupInPath("npm", filepath.Join(dest, "bin")) != "" {
		return nil
	}
	arch := map[string]string{"arm64": "arm64", "amd64": "x64"}[runtime.GOARCH]
	if arch == "" {
		return errors.New("Unsupported processor architecture.")
	}
	version := "v24.15.0"
	name := "node-" + version + "-" + runtime.GOOS + "-" + arch + ".tar.gz"
	if runtime.GOOS == "windows" {
		name = "node-" + version + "-win-" + arch + ".zip"
	}
	base := "https://nodejs.org/dist/" + version + "/"
	client := &http.Client{Timeout: 5 * time.Minute}
	get := func(url string) ([]byte, error) {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if e != nil {
			return nil, e
		}
		r, e := client.Do(req)
		if e != nil {
			return nil, e
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			return nil, fmt.Errorf("Download failed: HTTP %d", r.StatusCode)
		}
		return io.ReadAll(io.LimitReader(r.Body, 80<<20))
	}
	sums, e := get(base + "SHASUMS256.txt")
	if e != nil {
		return e
	}
	data, e := get(base + name)
	if e != nil {
		return e
	}
	sum := sha256.Sum256(data)
	if !strings.Contains(string(sums), hex.EncodeToString(sum[:])+"  "+name) {
		return errors.New("Node download integrity verification failed.")
	}
	temp, e := os.MkdirTemp(m.dir, "node-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(temp)
	if runtime.GOOS == "windows" {
		if err := unpackZip(ctx, bytes.NewReader(data), int64(len(data)), filepath.Join(temp, "bin"), strings.TrimSuffix(name, ".zip")+"/"); err != nil {
			return err
		}
		return m.activateRuntime(ctx, temp, "node24")
	}
	gz, e := gzip.NewReader(bytes.NewReader(data))
	if e != nil {
		return e
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	root := strings.TrimSuffix(name, ".tar.gz")
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		if h.Typeflag == tar.TypeDir && strings.TrimSuffix(h.Name, "/") == root {
			continue
		}
		rel, ok := strings.CutPrefix(h.Name, root+"/")
		if !ok || !filepath.IsLocal(rel) {
			return errors.New("Invalid path in the runtime archive.")
		}
		p := filepath.Join(temp, rel)
		switch h.Typeflag {
		case tar.TypeDir:
			e = os.MkdirAll(p, 0755)
		case tar.TypeReg:
			if e = os.MkdirAll(filepath.Dir(p), 0755); e == nil {
				var f *os.File
				f, e = os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_EXCL, os.FileMode(h.Mode)&0777)
				if e == nil {
					_, e = io.Copy(f, contextReader{ctx: ctx, reader: tr})
					f.Close()
				}
			}
		case tar.TypeSymlink:
			target := filepath.Clean(filepath.Join(filepath.Dir(rel), h.Linkname))
			if filepath.IsAbs(h.Linkname) || !filepath.IsLocal(target) {
				return errors.New("Invalid link in the runtime archive.")
			}
			e = os.Symlink(h.Linkname, p)
		}
		if e != nil {
			return e
		}
	}
	return m.activateRuntime(ctx, temp, "node24")
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func deepseekCredentialPath() string {
	home := os.Getenv("DSH_HOME")
	if home == "" {
		user, _ := os.UserHomeDir()
		home = filepath.Join(user, ".dsh")
	}
	return filepath.Join(home, ".credentials.yaml")
}
func deepseekCredentialMode(parent context.Context, executable, searchPath string) string {
	path := deepseekCredentialPath()
	if _, e := os.Stat(path); e != nil {
		return ""
	}
	real, e := filepath.EvalSymlinks(executable)
	if e != nil {
		return ""
	}
	module := filepath.Join(filepath.Dir(filepath.Dir(real)), "node_modules/@deepseek-ai/dsh-credentials-local/lib/index.js")
	searchPath = deepseekPath(executable, searchPath)
	node := lookupInPath("node", searchPath)
	if node == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	cmd := runtimeCommand(ctx, node, "--input-type=module", "-e", `import {readFileSync} from 'node:fs'; import {pathToFileURL} from 'node:url'; const {parseCredentialsDocument}=await import(pathToFileURL(process.argv[1])); const data=parseCredentialsDocument(readFileSync(process.argv[2],'utf8'),process.argv[2]); process.stdout.write(data.refs.has('DEEPSEEK_API_KEY')?'api_key':data.records.has('deepseek-account-platform/default')?'account':'');`, module, path)
	cmd.Env = append(os.Environ(), "PATH="+searchPath)
	out, e := cmd.Output()
	if e != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
