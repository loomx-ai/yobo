package engine

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

//go:embed deepseek-observation.mjs
var deepseekObservation string

func (h *Host) observeDeepSeek(ctx context.Context, info RuntimeInfo, in observationInput) (string, error) {
	launcher, err := filepath.EvalSymlinks(info.Path)
	if err != nil {
		return "", errors.New("The DeepSeek installation cannot run tool-free observation.")
	}
	launcher, err = filepath.Abs(launcher)
	if err != nil {
		return "", errors.New("The DeepSeek installation cannot run tool-free observation.")
	}
	searchPath := deepseekPath(info.Path, h.runtimes.Path())
	node := lookupInPath("node", searchPath)
	if node == "" {
		return "", errors.New("The DeepSeek installation cannot run tool-free observation.")
	}
	key := h.runtimes.credential()
	provider, model := deepseekRoute(info, key, in.Model)
	in.Model = model
	data, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	cmd := runtimeCommand(ctx, node, "--input-type=module", "-e", deepseekObservation, launcher, provider)
	cmd.Dir = h.dataDir
	cmd.Env = append(os.Environ(), "PATH="+searchPath)
	if key != "" {
		cmd.Env = append(cmd.Env, "DEEPSEEK_API_KEY="+key)
	}
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("The DeepSeek installation cannot run tool-free observation.")
	}
	var reply struct {
		Text, Status string
		Usage        object
	}
	if json.Unmarshal(out, &reply) != nil {
		return "", errors.New("DeepSeek did not return an observation result.")
	}
	if in.Usage != nil && reply.Usage != nil {
		in.Usage("observation", deepseekUsage(reply.Usage))
	}
	switch reply.Status {
	case "ok":
		return reply.Text, nil
	case "unsupported":
		return "", errors.New("This DeepSeek configuration does not support tool-free observation.")
	case "authentication":
		return "", errors.New("DeepSeek observation needs current authentication. Check the Agent in Settings.")
	default:
		return "", errors.New("DeepSeek observation failed. Check the selected model and authentication in Settings.")
	}
}
