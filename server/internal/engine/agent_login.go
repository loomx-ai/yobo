package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"yobo/server/internal/telemetry"
)

func probeClaude(ctx context.Context, searchPath string, info RuntimeInfo) RuntimeInfo {
	cmd := runtimeCommand(ctx, info.Path, "--cli", "auth", "status", "--json")
	cmd.Env = append(os.Environ(), "PATH="+searchPath)
	var output boundedBuffer
	cmd.Stdout = &output
	err := cmd.Run()
	var auth struct {
		LoggedIn   *bool  `json:"loggedIn"`
		Email      string `json:"email"`
		AuthMethod string `json:"authMethod"`
	}
	var exit *exec.ExitError
	if json.Unmarshal([]byte(output.String()), &auth) != nil || auth.LoggedIn == nil ||
		(err != nil && (*auth.LoggedIn || !errors.As(err, &exit) || exit.ExitCode() != 1)) {
		info.Status = "failed"
		info.Error = "Could not check Claude sign-in."
		return info
	}
	if !*auth.LoggedIn {
		info.Status = "authentication_required"
		return info
	}
	info.Authenticated = true
	if auth.AuthMethod == "api_key" {
		info.AuthMode = "api_key"
	} else {
		info.Account = strings.TrimSpace(auth.Email)
	}
	return info
}

type LoginOptions struct {
	Region string `json:"region"`
	Key    string `json:"key"`
	Path   string `json:"path"`
}

func loginArgs(info RuntimeInfo, region string) []string {
	switch info.Engine {
	case "codex", "qoder", "qoder-cn", "cursor":
		return []string{"login"}
	case "devin":
		return []string{"auth", "login"}
	case "auggie":
		return []string{"auth", "login", "--headless"}
	case "kiro":
		return []string{"login", "--license", "free"}
	case "zcode":
		if region == "cn" {
			return []string{"login", "bigmodel"}
		}
		return []string{"login", "zai"}
	case "antigravity":
		return []string{"acp", "--login", "--app-data-dir", antigravityDataDir}
	case "claude":
		return []string{"--cli", "auth", "login"}
	case "copilot":
		return []string{"login", "--web-flow"}
	case "grok":
		return []string{"login", "--oauth"}
	case "kimi", "minimax":
		if info.Engine == "kimi" && strings.HasPrefix(strings.TrimPrefix(info.Version, "v"), "1.") {
			return []string{"login"}
		}
		if region != "global" {
			region = "cn"
			if info.Engine == "kimi" {
				region = "mainland-cn"
			}
		}
		return []string{"login", "--region", region}
	}
	return nil
}

var acpLoginMethods = map[string]string{"gemini": "oauth-personal", "codebuddy": "external", "cline": "cline"}

func (m *RuntimeManager) LoginAgent(parent context.Context, name string, options LoginOptions) (result error) {
	if err := parent.Err(); err != nil {
		return err
	}
	key := strings.TrimSpace(options.Key)
	if usesAgentKey(name) != (key != "") || len(options.Key) > 512 || strings.ContainsAny(key, "\x00\r\n") {
		return errors.New("Invalid credential format.")
	}
	m.mu.Lock()
	info := m.entries[name]
	if m.closed || m.logins[name] || m.installing[name] != nil || info.Path == "" || info.Progress != "" ||
		(options.Path != "" && info.Path != options.Path) || (key != "" && info.Path != options.Path) ||
		(info.Status != "authentication_required" && !(info.Status == "ready" && (key != "" || name == "claude" && info.AuthMode != "api_key"))) {
		m.mu.Unlock()
		return errors.New("Sign-in is unavailable. Check the agent and try again.")
	}
	m.logins[name] = true
	m.workWG.Add(1)
	m.mu.Unlock()
	telemetry.Count("runtime", telemetry.Engine(name), "login_started")
	telemetry.Count("setup", "", "auth_started")
	defer m.workWG.Done()
	defer func() {
		m.mu.Lock()
		delete(m.logins, name)
		m.mu.Unlock()
		if result == nil {
			telemetry.Count("runtime", telemetry.Engine(name), "login_ok")
			telemetry.Count("setup", "", "auth_completed")
		} else {
			telemetry.Count("runtime", telemetry.Engine(name), "login_failed")
		}
	}()

	ctx, cancel := context.WithTimeout(m.ctx, 3*time.Minute)
	defer cancel()
	stop := context.AfterFunc(parent, cancel)
	defer stop()
	searchPath := deepseekPath(info.Path, m.Path())
	if key != "" {
		return m.saveAgentKey(ctx, info, key)
	}
	var err error
	if method := acpLoginMethods[name]; method != "" {
		err = checkAgentSession(ctx, searchPath, info, "", method)
	} else if args := loginArgs(info, options.Region); len(args) != 0 {
		path := info.Path
		if name == "zcode" {
			path = companionPath(info)
			if path == "" {
				path = lookupInPath("zcode", searchPath)
			}
			if path == "" {
				return errors.New("Sign-in is unavailable. Check the agent and try again.")
			}
		}
		cmd := runtimeCommand(ctx, path, args...)
		cmd.Env = append(os.Environ(), "PATH="+searchPath)
		cmd.Env = append(cmd.Env, externalAgents[name].Env...)
		err = cmd.Run()
	} else {
		return errors.New("Unsupported engine.")
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("Sign-in timed out. Please try again.")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	current := m.find(ctx, name, info.Path)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed && ctx.Err() == nil && m.entries[name].Path == info.Path {
		m.entries[name] = current
		delete(m.modelCatalogs, name)
		if err == nil && current.Status == "ready" && current.Authenticated {
			return nil
		}
	}
	return errors.New("Sign-in did not complete. Please try again.")
}
