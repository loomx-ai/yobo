package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const antigravityDataDir = "yobo-antigravity-cli"

func antigravityACPCommand(path, searchPath, dir string) *exec.Cmd {
	// Antigravity requires a worker per session for client-supplied HTTP MCP.
	cmd := exec.Command(path, "acp", "--process-per-session", "--app-data-dir", antigravityDataDir)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+searchPath)
	return cmd
}

func probeAntigravity(parent context.Context, searchPath string, info RuntimeInfo) RuntimeInfo {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	help := runtimeCommand(ctx, info.Path, "acp", "--help")
	help.Env = append(os.Environ(), "PATH="+searchPath)
	var output boundedBuffer
	help.Stdout, help.Stderr = &output, &output
	if err := help.Run(); err != nil || !strings.Contains(output.String(), "--process-per-session") {
		info.Status = "incompatible"
		info.Error = "Install or update Antigravity CLI, then detect agents again."
		return info
	}

	info.Status = "failed"
	info.Error = "Unable to start Antigravity ACP. Check the executable and try again."
	dir, err := os.MkdirTemp("", "yobo-antigravity-probe-")
	if err != nil {
		return info
	}
	defer os.RemoveAll(dir)
	client, err := startRPC(ctx, antigravityACPCommand(info.Path, searchPath, dir), nil)
	if err != nil {
		return info
	}
	defer client.Close()
	server := &acpServer{client: client, engine: info.Engine}
	var session object
	if err = server.initialize(ctx); err == nil {
		session, err = server.newSession(ctx, dir, []any{})
	}
	var authRequired rpcAuthRequiredError
	if errors.As(err, &authRequired) {
		info.Status, info.Error = "authentication_required", ""
		return info
	}
	if err != nil || server.closeSession(ctx, str(session, "sessionId")) != nil {
		return info
	}
	info.Status, info.Error, info.Authenticated = "ready", "", true
	return info
}

func antigravityConfig(result object, id string) object {
	for _, value := range array(result, "configOptions") {
		option, _ := value.(map[string]any)
		if str(option, "id") == id {
			return option
		}
	}
	return nil
}

func (s *acpServer) setAntigravityConfig(ctx context.Context, sid, id, value string) (object, error) {
	raw, err := s.client.Call(ctx, "session/set_config_option", object{"sessionId": sid, "configId": id, "value": value})
	if err != nil {
		return nil, err
	}
	result := decode(raw)
	if str(antigravityConfig(result, id), "currentValue") != value {
		return nil, fmt.Errorf("Antigravity did not confirm %s %q.", id, value)
	}
	return result, nil
}

func antigravityNativeModelIDs(created object) map[string]bool {
	nativeIDs := map[string]bool{}
	for _, value := range array(obj(created, "models"), "availableModels") {
		row, _ := value.(map[string]any)
		nativeIDs[str(row, "modelId")] = true
	}
	return nativeIDs
}

func (s *acpServer) antigravityModels(ctx context.Context, sid string, created object) ([]ModelOption, error) {
	modes := antigravityConfig(created, "model")
	current := str(modes, "currentValue")
	nativeIDs := antigravityNativeModelIDs(created)
	models := []ModelOption{}
	for _, value := range array(modes, "options") {
		row, _ := value.(map[string]any)
		id := str(row, "value")
		if id == "" {
			continue
		}
		result := created
		if id != current {
			var err error
			result, err = s.setAntigravityConfig(ctx, sid, "model", id)
			if err != nil {
				return nil, err
			}
		}
		option := ModelOption{ID: id, Label: str(row, "name"), IsDefault: id == current}
		if option.Label == "" {
			option.Label = id
		}
		thought := antigravityConfig(result, "thought_level")
		option.DefaultReasoningEffort = str(thought, "currentValue")
		for _, value := range array(thought, "options") {
			level, _ := value.(map[string]any)
			effort := str(level, "value")
			if effort == "" {
				continue
			}
			reasoning := ReasoningOption{Effort: effort, Description: str(level, "name")}
			if nativeID := id + "-" + effort; nativeIDs[nativeID] {
				reasoning.NativeModelID = nativeID
			}
			option.ReasoningEfforts = append(option.ReasoningEfforts, reasoning)
		}
		models = append(models, option)
	}
	if len(models) == 0 {
		return nil, errors.New("Antigravity did not return a model catalog.")
	}
	return models, nil
}

func (s *acpServer) setAntigravitySelection(ctx context.Context, sid string, created object, model, effort string) error {
	if model != "" {
		hasBaseModel := false
		for _, value := range array(antigravityConfig(created, "model"), "options") {
			option, _ := value.(map[string]any)
			if str(option, "value") == model {
				hasBaseModel = true
				break
			}
		}
		if hasBaseModel {
			if _, err := s.setAntigravityConfig(ctx, sid, "model", model); err != nil {
				return err
			}
		} else {
			if !antigravityNativeModelIDs(created)[model] {
				return ErrModelUnavailable
			}
			if err := s.setModel(ctx, sid, model, created); err != nil {
				return err
			}
		}
	}
	if effort != "" {
		_, err := s.setAntigravityConfig(ctx, sid, "thought_level", effort)
		return err
	}
	return nil
}
