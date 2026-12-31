package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var agentKeyEnv = map[string]string{
	"qwen": "OPENAI_API_KEY", "mimo": "XIAOMI_API_KEY", "opencode": "OPENCODE_API_KEY", "opencode2": "OPENCODE_API_KEY",
	"pi": "OPENAI_API_KEY", "omp": "OPENAI_API_KEY", "goose": "OPENAI_API_KEY", "hermes": "OPENROUTER_API_KEY",
	"droid": "FACTORY_API_KEY", "kilo": "KILO_API_KEY", "muse": "META_API_KEY",
}

func usesAgentKey(name string) bool { return agentKeyEnv[name] != "" }

// Both adapters have a companion runtime in the same npm installation.
// Resolve it from the selected executable, never the project directory.
func companionPath(info RuntimeInfo) string {
	path := info.Path
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) != "node_modules" {
			continue
		}
		var companion string
		switch info.Engine {
		case "pi":
			companion = filepath.Join(dir, "@earendil-works", "pi-coding-agent")
		case "zcode":
			companion = filepath.Join(dir, "zcode-app-cli", "bin", "zcode.js")
		default:
			return ""
		}
		if _, err := os.Stat(companion); err == nil {
			return companion
		}
		break
	}
	return ""
}

func agentKeyID(info RuntimeInfo) string {
	path := info.Path
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return info.Engine + "-" + hash(path)
}

func (m *RuntimeManager) agentKey(info RuntimeInfo) string {
	if !usesAgentKey(info.Engine) {
		return ""
	}
	id := agentKeyID(info)
	m.mu.Lock()
	key, ok := m.agentKeys[id]
	m.mu.Unlock()
	if ok {
		return key
	}
	stored, err := m.credentialStore.Get(id)
	if err != nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, exists := m.agentKeys[id]; exists {
		return current
	}
	m.agentKeys[id] = stored
	return stored
}

func (m *RuntimeManager) saveAgentKey(ctx context.Context, info RuntimeInfo, key string) error {
	id := agentKeyID(info)
	m.mu.Lock()
	if m.closed || ctx.Err() != nil || m.entries[info.Engine].Path != info.Path {
		m.mu.Unlock()
		return errors.New("Sign-in is unavailable. Check the agent and try again.")
	}
	m.agentKeys[id] = key
	m.agentRevisions[id]++
	info.CredentialRevision = m.agentRevisions[id]
	info.AuthMode, info.Authenticated, info.Status = "api_key", true, "ready"
	m.entries[info.Engine] = info
	delete(m.modelCatalogs, info.Engine)
	m.mu.Unlock()
	if err := m.credentialStore.Set(id, key); err != nil {
		return errors.New("Secure storage is unavailable. Credentials will only last for this session.")
	}
	return nil
}

func externalCommand(info RuntimeInfo, searchPath, dir, key string) *exec.Cmd {
	args := externalAgents[info.Engine].Args
	env := append(os.Environ(), "PATH="+searchPath)
	env = append(env, externalAgents[info.Engine].Env...)
	if info.Engine == "pi" || info.Engine == "zcode" {
		if path := companionPath(info); path != "" {
			if info.Engine == "pi" {
				env = append(env, "PI_ACP_PI_PACKAGE_DIR="+path)
			} else {
				env = append(env, "ZCODE_BIN="+path)
			}
		}
	}
	if name := agentKeyEnv[info.Engine]; name != "" && key != "" {
		env = append(env, name+"="+key)
		switch info.Engine {
		case "goose":
			env = append(env, "GOOSE_PROVIDER=openai", "GOOSE_MODEL=gpt-4o-mini")
		case "qwen":
			const endpoint = "https://dashscope.aliyuncs.com/compatible-mode/v1"
			const model = "qwen3-coder-plus"
			env = append(env, "OPENAI_BASE_URL="+endpoint, "OPENAI_MODEL="+model)
			args = append(append([]string{}, args...), "--auth-type", "openai", "--openai-base-url", endpoint, "--model", model)
		}
	}
	cmd := exec.Command(info.Path, args...)
	cmd.Env, cmd.Dir = env, dir
	return cmd
}

func (m *RuntimeManager) configuredAgent(info RuntimeInfo) RuntimeInfo {
	id := agentKeyID(info)
	m.mu.Lock()
	info.CredentialRevision = m.agentRevisions[id]
	m.mu.Unlock()
	info.AuthMode, info.Authenticated = "api_key", true
	return info
}

func checkAgentSession(ctx context.Context, searchPath string, info RuntimeInfo, key, method string) error {
	dir, err := os.MkdirTemp("", "yobo-agent-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	client, err := startRPC(ctx, externalCommand(info, searchPath, dir, key), nil)
	if err != nil {
		return err
	}
	defer client.Close()
	server := &acpServer{client: client, engine: info.Engine, isolated: true}
	if err := server.initialize(ctx); err != nil {
		return err
	}
	if method != "" {
		_, err := client.Call(ctx, "authenticate", object{"methodId": method})
		return err
	}
	// Opening a Hermes session starts its persistent gateway. Its handshake
	// already reports the configured provider alongside the setup method.
	if info.Engine == "hermes" && len(server.authMethods) > 0 {
		for _, entry := range server.authMethods {
			auth, _ := entry.(object)
			if id := str(auth, "id"); id != "" && id != "hermes-setup" {
				return nil
			}
		}
		return rpcAuthRequiredError("No provider configured.")
	}
	raw, err := client.Call(ctx, "session/new", object{"cwd": dir, "mcpServers": []any{}})
	if err != nil {
		return err
	}
	created := decode(raw)
	session := str(created, "sessionId")
	if session == "" {
		return errors.New("Could not check agent sign-in.")
	}
	if server.canClose {
		_ = server.closeSession(ctx, session)
	}
	// These CLIs can create an empty session before a provider is configured.
	switch info.Engine {
	case "omp", "hermes":
		if len(externalModels(created)) == 0 {
			return rpcAuthRequiredError("No model configured.")
		}
	case "zcode":
		if strings.HasPrefix(str(modelConfig(created), "currentValue"), "builtin:") && !zcodeConfigured() {
			return rpcAuthRequiredError("Sign in to ZCode.")
		}
	}
	return nil
}

func zcodeConfigured() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	for _, file := range []string{"credentials.json", "provider_config.json"} {
		if f, err := os.Stat(filepath.Join(home, ".zcode", "v2", file)); err == nil && f.Mode().IsRegular() && f.Size() > 2 {
			return true
		}
	}
	return false
}

var providerCredentials = regexp.MustCompile(`\b[1-9][0-9]* (?:credentials?|environment variables?)\b`)

func (m *RuntimeManager) probeExternal(parent context.Context, searchPath string, info RuntimeInfo) RuntimeInfo {
	if cursorLocal(info) {
		info.AuthMode, info.Authenticated = "local", true
		return info
	}
	if m.agentKey(info) != "" {
		return m.configuredAgent(info)
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	if info.Engine == "devin" {
		// An unauthenticated status also exits successfully. Starting a chat
		// session can block waiting for a model even before login.
		cmd := runtimeCommand(ctx, info.Path, "auth", "status")
		cmd.Env = append(os.Environ(), "PATH="+searchPath, "NO_COLOR=1")
		var output boundedBuffer
		cmd.Stdout, cmd.Stderr = &output, &output
		if err := cmd.Run(); err != nil || strings.TrimSpace(output.String()) == "" {
			info.Status, info.Error = "failed", "Could not check agent sign-in."
			return info
		}
		info.Authenticated = !strings.Contains(strings.ToLower(output.String()), "not logged in")
	} else if info.Engine == "mimo" || info.Engine == "kilo" {
		cmd := runtimeCommand(ctx, info.Path, "auth", "list", "--pure")
		cmd.Env = append(os.Environ(), "PATH="+searchPath, "NO_COLOR=1")
		var output boundedBuffer
		cmd.Stdout, cmd.Stderr = &output, &output
		info.Authenticated = cmd.Run() == nil && providerCredentials.MatchString(output.String())
	} else {
		err := checkAgentSession(ctx, searchPath, info, "", "")
		var required rpcAuthRequiredError
		if err != nil && !errors.As(err, &required) && !((info.Engine == "minimax" || info.Engine == "goose") && strings.Contains(err.Error(), "-32603")) {
			info.Status, info.Error = "failed", "Could not check agent sign-in."
			return info
		}
		info.Authenticated = err == nil
	}
	if !info.Authenticated {
		info.Status = "authentication_required"
	}
	return info
}

func (m *RuntimeManager) probeOpenCode(ctx context.Context, searchPath string, info RuntimeInfo) RuntimeInfo {
	if m.agentKey(info) != "" {
		return m.configuredAgent(info)
	}
	cmd := runtimeCommand(ctx, info.Path, "auth", "list", "--standalone", "--format", "json")
	cmd.Env = append(os.Environ(), "PATH="+searchPath, "OPENCODE_DB="+filepath.Join(filepath.Dir(m.dir), "opencode.db"))
	var output boundedBuffer
	cmd.Stdout = &output
	var providers []struct{ Connections []json.RawMessage }
	info.AuthMode = "local"
	if cmd.Run() == nil && json.Unmarshal([]byte(output.String()), &providers) == nil {
		for _, provider := range providers {
			if len(provider.Connections) != 0 {
				info.AuthMode = "cli"
				break
			}
		}
	}
	return info
}
