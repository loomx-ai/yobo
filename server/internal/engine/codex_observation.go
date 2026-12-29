package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var errCodexObservationUnsupported = errors.New("This Codex configuration does not support tool-free observation.")

func (h *Host) observeCodex(ctx context.Context, info RuntimeInfo, in observationInput) (string, error) {
	shared, err := h.sharedCodex(ctx, info)
	if err != nil {
		return "", errCodexObservationUnsupported
	}
	dir := in.Directory
	if dir == "" {
		dir = h.dataDir
	}
	raw, err := shared.client.Call(ctx, "config/read", object{"includeLayers": false, "cwd": dir})
	if err != nil {
		return "", errCodexObservationUnsupported
	}
	config := obj(decode(raw), "config")
	profile := obj(obj(config, "profiles"), str(config, "profile"))
	value := func(key string) string {
		if selected := str(profile, key); selected != "" {
			return selected
		}
		return str(config, key)
	}
	if provider := value("model_provider"); provider != "" && provider != "openai" {
		return "", errCodexObservationUnsupported
	}
	if in.Model == "" {
		in.Model = value("model")
		if in.Model == "" {
			models, err := h.Models(ctx, "codex")
			if err != nil {
				return "", errCodexObservationUnsupported
			}
			for _, model := range models {
				if model.IsDefault {
					in.Model = model.ID
					break
				}
			}
			if in.Model == "" {
				return "", errors.New("Codex did not resolve a default model for observation.")
			}
		}
	}
	if in.ReasoningEffort == "" {
		in.ReasoningEffort = value("model_reasoning_effort")
	}
	raw, err = shared.client.Call(ctx, "account/read", object{"refreshToken": false})
	if err != nil {
		return "", errCodexObservationUnsupported
	}
	account := str(obj(decode(raw), "account"), "type")
	endpoint, err := codexObservationEndpoint(account, value("openai_base_url"), value("chatgpt_base_url"))
	if err != nil {
		return "", err
	}
	return h.relayCodexObservation(ctx, info.Path, endpoint, value("cli_auth_credentials_store"), in)
}

func codexObservationEndpoint(account, configured, chatgpt string) (string, error) {
	var official string
	switch account {
	case "chatgpt":
		official = "https://chatgpt.com/backend-api/codex"
		if chatgpt != "" && strings.TrimRight(chatgpt, "/") != "https://chatgpt.com/backend-api" {
			return "", errCodexObservationUnsupported
		}
	case "apiKey":
		official = "https://api.openai.com/v1"
	default:
		return "", errors.New("Codex observation needs current authentication. Check the Agent in Settings.")
	}
	if configured == "" {
		configured = official
	}
	base := strings.TrimRight(configured, "/")
	if base == official {
		return base + "/responses", nil
	}
	target, err := url.Parse(base)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.User != nil || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" || !net.ParseIP(target.Hostname()).IsLoopback() {
		return "", errCodexObservationUnsupported
	}
	return base + "/responses", nil
}

type codexObservationResult struct {
	text string
	err  error
}

func (h *Host) relayCodexObservation(ctx context.Context, executable, endpoint, authStore string, in observationInput) (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", errCodexObservationUnsupported
	}
	defer listener.Close()
	privatePath := "/" + token()
	results := make(chan codexObservationResult, 1)
	var used atomic.Bool
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != privatePath+"/responses" || !used.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body := http.MaxBytesReader(w, r.Body, 1<<20)
		text, err := codexObservationResponse(r.Context(), endpoint, in, body, r.Header)
		results <- codexObservationResult{text, err}
		// The native process supplies authentication only. It never receives a model response to execute.
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	dir, err := os.MkdirTemp("", "yobo-codex-observation-")
	if err != nil {
		return "", errCodexObservationUnsupported
	}
	defer os.RemoveAll(dir)
	base := "http://" + listener.Addr().String() + privatePath
	args := []string{"exec", "--ignore-user-config", "--ignore-rules", "--skip-git-repo-check", "--ephemeral", "--json",
		"--model", in.Model, "-c", "model_provider=yobo_observation",
		"-c", `model_providers.yobo_observation={name="OpenAI",base_url=` + strconv.Quote(base) + `,wire_api="responses",requires_openai_auth=true,supports_websockets=false,request_max_retries=0,stream_max_retries=0}`,
		"-c", "features.enable_request_compression=false", "-c", "features.hooks=false", "-c", "features.plugins=false",
		"-c", "features.apps=false", "-c", "mcp_servers={}"}
	if authStore != "" {
		args = append(args, "-c", "cli_auth_credentials_store="+strconv.Quote(authStore))
	}
	if in.ReasoningEffort != "" {
		args = append(args, "-c", "model_reasoning_effort="+strconv.Quote(in.ReasoningEffort))
	}
	nativeCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := runtimeCommand(nativeCtx, executable, append(args, "-")...)
	noProxy := "127.0.0.1," + os.Getenv("NO_PROXY") + "," + os.Getenv("no_proxy")
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "PATH="+h.runtimes.Path(), "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	cmd.Stdin = strings.NewReader("Generate a text response.")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Run()
	}()
	defer func() { stop(); <-done }()
	select {
	case result := <-results:
		return result.text, result.err
	case <-done:
		select {
		case result := <-results:
			return result.text, result.err
		default:
			return "", errCodexObservationUnsupported
		}
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func codexObservationResponse(ctx context.Context, endpoint string, in observationInput, request io.Reader, headers http.Header) (string, error) {
	var native struct {
		Model     string `json:"model"`
		Reasoning *struct {
			Effort  string `json:"effort,omitempty"`
			Summary string `json:"summary,omitempty"`
		} `json:"reasoning"`
	}
	if json.NewDecoder(request).Decode(&native) != nil || native.Model != in.Model || !strings.HasPrefix(headers.Get("Authorization"), "Bearer ") {
		return "", errCodexObservationUnsupported
	}
	params := object{
		"model": in.Model, "instructions": in.Instructions, "store": false, "stream": true,
		"input": []any{object{"role": "user", "content": []any{object{"type": "input_text", "text": in.Prompt}}}},
		"tools": []any{}, "tool_choice": "none", "parallel_tool_calls": false,
	}
	if native.Reasoning != nil {
		params["reasoning"] = native.Reasoning
	}
	if in.ServiceTier != "" {
		params["service_tier"] = in.ServiceTier
	}
	if in.OutputSchema != nil {
		params["text"] = object{"format": object{"type": "json_schema", "name": "yobo_observation", "schema": in.OutputSchema, "strict": true}}
	}
	body, err := json.Marshal(params)
	if err != nil {
		return "", errCodexObservationUnsupported
	}
	upstream, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", errCodexObservationUnsupported
	}
	for _, name := range []string{"Authorization", "ChatGPT-Account-Id", "OpenAI-Organization", "OpenAI-Project", "OpenAI-Beta", "Originator", "User-Agent", "Version"} {
		if value := headers.Get(name); value != "" {
			upstream.Header.Set(name, value)
		}
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Accept", "text/event-stream")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(upstream)
	if err != nil {
		return "", errors.New("Codex observation could not reach its configured model endpoint.")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		return readCodexObservation(response.Body, in.Usage)
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", errors.New("Codex observation needs current authentication. Check the Agent in Settings.")
	default:
		return "", fmt.Errorf("Codex observation failed (HTTP %d). Check the selected model in Settings.", response.StatusCode)
	}
}

func readCodexObservation(body io.Reader, report usageSink) (string, error) {
	scanner := bufio.NewScanner(io.LimitReader(body, 4<<20))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var text strings.Builder
	for scanner.Scan() {
		line, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		var event struct {
			Type, Delta string
			Response    struct {
				Status string
				Usage  object
			}
			Item struct{ Type string }
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &event) != nil {
			continue
		}
		switch event.Type {
		case "response.output_text.delta":
			text.WriteString(event.Delta)
		case "response.output_item.added", "response.output_item.done":
			if event.Item.Type != "message" && event.Item.Type != "reasoning" {
				return "", errCodexObservationUnsupported
			}
		case "response.completed", "response.incomplete", "response.failed":
			if usage := event.Response.Usage; report != nil && usage != nil {
				report("observation", codexUsage(object{
					"inputTokens": usage["input_tokens"], "cachedInputTokens": obj(usage, "input_tokens_details")["cached_tokens"],
					"outputTokens": usage["output_tokens"], "reasoningOutputTokens": obj(usage, "output_tokens_details")["reasoning_tokens"],
					"totalTokens": usage["total_tokens"],
				}))
			}
			if event.Response.Status == "completed" && text.Len() > 0 {
				return text.String(), nil
			}
			return "", errors.New("Codex did not return a complete observation result.")
		}
	}
	return "", errors.New("Codex did not return a complete observation result.")
}
