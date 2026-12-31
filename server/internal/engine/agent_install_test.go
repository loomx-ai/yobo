package engine

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"yobo/server/internal/secrets/secretstest"
)

func TestAgentSetupCoverage(t *testing.T) {
	for _, name := range engines {
		if !SupportsInstall(name) {
			t.Fatalf("missing managed install for %s", name)
		}
		switch name {
		case "hermes", "kiro", "devin", "muse", "goose", "omp", "grok", "antigravity", "cursor", "qoder", "codex", "opencode", "deepseek":
		default:
			if externalAgents[name].NPMPackage == "" {
				t.Fatalf("missing package for %s", name)
			}
		}
		if name != "deepseek" && acpLoginMethods[name] == "" && !usesAgentKey(name) && loginArgs(RuntimeInfo{Engine: name}, "") == nil {
			t.Fatalf("missing login for %s", name)
		}
	}
	if SupportsInstall("unknown") || matchesVersion("v2.0.11", "2.0.1") {
		t.Fatal("invalid installation accepted")
	}
}

func TestAgentReleases(t *testing.T) {
	for _, engine := range []string{"devin", "goose", "kiro", "muse", "omp", "uv"} {
		for _, system := range []string{"darwin", "linux", "windows"} {
			for _, arch := range []string{"amd64", "arm64"} {
				target := system + "/" + arch
				release := agentReleases[engine][target]
				digest, err := hex.DecodeString(release.SHA256)
				if err != nil || len(digest) != 32 || !strings.HasPrefix(release.URL, "https://") || !filepath.IsLocal(release.Path) || !strings.Contains(release.URL, installVersions[engine]) {
					t.Fatalf("Invalid release for %s on %s", engine, target)
				}
			}
		}
	}
}

func TestAgentKeyScopeAndRestoration(t *testing.T) {
	for name := range agentKeyEnv {
		t.Run(name, func(t *testing.T) {
			store := secretstest.NewStore()
			manager := isolatedRuntimes(t)
			manager.credentialStore = store
			path := filepath.Join(t.TempDir(), "agent")
			info := RuntimeInfo{Engine: name, Path: path, Status: "authentication_required"}
			manager.entries[name] = info
			const key = "secret-for-agent-test"
			for _, invalid := range []LoginOptions{{Path: path + "-changed", Key: key}, {Key: key}, {Path: path}, {Path: path, Key: "a\nb"}} {
				if err := manager.LoginAgent(t.Context(), name, invalid); err == nil {
					t.Fatal("accepted invalid credentials")
				}
			}
			if err := manager.LoginAgent(t.Context(), name, LoginOptions{Path: path, Key: key}); err != nil {
				t.Fatal(err)
			}
			current, err := manager.Get(name)
			if err != nil || current.AuthMode != "api_key" || !current.Authenticated || current.CredentialRevision == 0 {
				t.Fatal(current, err)
			}
			raw, err := json.Marshal(manager.Infos())
			if err != nil || strings.Contains(string(raw), key) {
				t.Fatal("runtime information disclosed the key")
			}
			restored := isolatedRuntimes(t)
			restored.credentialStore = store
			if restored.agentKey(info) != key || restored.agentKey(RuntimeInfo{Engine: name, Path: path + "-changed"}) != "" ||
				restored.agentKey(RuntimeInfo{Engine: "gemini", Path: path}) != "" {
				t.Fatal("credentials were not limited to the configured executable")
			}
			if name != "opencode" {
				cmd := externalCommand(info, manager.Path(), t.TempDir(), key)
				envName := agentKeyEnv[name]
				if strings.Contains(strings.Join(cmd.Args, " "), key) || !slices.Contains(cmd.Env, envName+"="+key) {
					t.Fatal("key must only be passed through the agent environment")
				}
			}
			if err := manager.LoginAgent(t.Context(), name, LoginOptions{Path: path, Key: "replacement"}); err != nil {
				t.Fatal(err)
			}
			if updated, _ := manager.Get(name); updated.CredentialRevision == current.CredentialRevision {
				t.Fatal("changing a key did not invalidate the catalog")
			}
		})
	}
}

func TestRealAgentInstall(t *testing.T) {
	names := os.Getenv("YOBO_TEST_AGENT_INSTALL")
	if names == "" {
		t.Skip("set YOBO_TEST_AGENT_INSTALL to a comma-separated list of agents in an isolated environment")
	}
	for _, name := range strings.Split(names, ",") {
		t.Run(name, func(t *testing.T) {
			if !SupportsInstall(name) {
				t.Fatal("unsupported agent")
			}
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			manager := NewRuntimes(t.TempDir())
			defer manager.Close()
			if os.Getenv("YOBO_TEST_AGENT_BOOTSTRAP_NODE") == "1" {
				if err := manager.prepareNode(t.Context()); err != nil {
					t.Fatal(err)
				}
				if !manager.nodeSupported(t.Context(), name) {
					t.Fatal("managed Node.js failed the version check")
				}
			}
			if err := manager.install(t.Context(), name); err != nil {
				t.Fatal(err)
			}
			info := manager.Probe(t.Context(), name, "")
			t.Log(info.Status, info.Version, info.AuthMode)
			if info.Path != managedExecutable(filepath.Join(manager.dir, name), name) || !matchesVersion(info.Version, installVersions[name]) ||
				(info.Status != "ready" && info.Status != "authentication_required") {
				t.Fatal("installed runtime did not pass detection")
			}
		})
	}
}
