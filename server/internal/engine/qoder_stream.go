package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Qoder 1.1.81 removed the legacy per-process SDK handshake. Use the
// SDK daemon outside the verified legacy range.
func qoderUsesLegacyStream(version string) bool {
	version = strings.TrimPrefix(version, "v")
	var major, minor, patch int
	n, _ := fmt.Sscanf(version, "%d.%d.%d", &major, &minor, &patch)
	return n == 3 && major == 1 && minor == 1 && patch >= 32 && patch <= 80 &&
		version == fmt.Sprintf("%d.%d.%d", major, minor, patch)
}

// Both Qoder transports expose priority next and command lifecycle receipts.
func (h *Host) qoderStream(ctx context.Context, info RuntimeInfo, in Input) (result string, resultErr error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	eventCtx, stopEvents := context.WithCancel(h.ctx)
	defer stopEvents()
	dir := in.Directory
	if dir == "" {
		dir = h.dataDir
	}
	legacy := qoderUsesLegacyStream(info.Version)
	args := []string{"--print", "--no-session-persistence", "--output-format", "stream-json", "--input-format", "stream-json", "--include-partial-messages"}
	model := in.Model
	mode := map[string]string{"ask": "default", "auto": "auto", "full": "bypassPermissions"}[in.ApprovalMode]
	if legacy {
		args = append(args, "--cwd", dir)
		if in.Instructions != "" {
			args = append(args, "--append-system-prompt", in.Instructions)
		}
		if in.ApprovalMode == "full" {
			mode = "bypass_permissions"
		}
	} else {
		args = append(args, "--permission-prompt-tool", "stdio")
		if model == "" {
			model = "auto"
		}
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if in.ReasoningEffort != "" {
		args = append(args, "--reasoning-effort", in.ReasoningEffort)
	}
	if mode != "" {
		args = append(args, "--permission-mode", mode)
	}
	if !legacy && in.ApprovalMode == "full" {
		args = append(args, "--dangerously-skip-permissions")
	}
	if in.observation {
		args = append(args, "--tools", "", "--disallowed-tools", "*", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
			"--setting-sources", "user", "--max-model-request-retries", "1",
			"--system-prompt", in.Instructions, "--settings", `{
				"disableAllHooks": true,
				"tools": {"exclude": ["mcp_call", "mcp_list", "mcp_get"]},
				"mcp": {"lazyLoad": false},
				"agentsMdExcludes": ["**"],
				"context": {"fileName": [".yobo-observation-no-context"], "loadMemoryFromIncludeDirectories": false},
				"security": {"blockGitExtensions": true, "allowedExtensions": ["^$"]}
			}`)
		in.Instructions = ""
		mode = "dontAsk"
	}
	closeTools := func() {}
	if len(in.Tools) > 0 {
		url, key, closeServer, err := toolServer(ctx, in)
		if err != nil {
			return "", err
		}
		closeTools = closeServer
		server := object{"type": "http", "url": url, "headers": object{"Authorization": "Bearer " + key}}
		if !legacy {
			server["timeout"] = 30 * 60 * 1000
		}
		config, _ := json.Marshal(object{"mcpServers": object{"yobo": server}})
		args = append(args, "--mcp-config", string(config))
	}
	defer closeTools()
	frames := make(chan object, 256)
	cmdArgs := args
	env := append(os.Environ(), "PATH="+h.runtimes.Path())
	var meter qoderMeter
	if in.Usage != nil {
		env = append(env, "QODER_EXPOSE_TOKEN_USAGE=1")
		meter = newQoderMeter(in.Usage)
		defer meter.flushMessages()
	}
	if !legacy {
		cmdArgs = []string{"--sdk"}
		env = append(env, "QODER_AGENT_SDK_DAEMON=1")
	}
	if in.observation {
		env = append(env, "QODER_MEMORY=0", "QODER_MEMORY_USER=0", "QODER_MCP_LAZY=0")
	}
	cmd := exec.Command(info.Path, cmdArgs...)
	cmd.Dir, cmd.Env = dir, env
	client, err := startRPC(h.ctx, cmd, func(m wire) {
		select {
		case frames <- decode(m.Raw):
		case <-eventCtx.Done():
		}
	})
	if err != nil {
		return "", err
	}
	var permissions sync.WaitGroup
	defer func() {
		cancel()
		if !legacy {
			qoderShutdown(client, frames)
		}
		stopEvents()
		client.Close()
		permissions.Wait()
		resultErr = client.shutdownError(h.ctx, resultErr)
	}()
	setupTimeout := 45 * time.Second
	if !legacy {
		setupTimeout = 120 * time.Second
	}
	setupCtx, stopSetup := context.WithTimeout(ctx, setupTimeout)
	session := ""
	if legacy {
		_, err = qoderControl(setupCtx, client, frames, "", "init", object{"subtype": "initialize"})
	} else {
		observationModel := ""
		if in.observation {
			observationModel = model
		}
		session, err = qoderDaemonSession(setupCtx, client, frames, dir, in.Instructions, mode, observationModel, args)
	}
	stopSetup()
	if err != nil {
		return "", err
	}
	if session != "" && in.Native != nil {
		in.Native(session)
	}
	pending := map[string]bool{}
	accepted := map[string]func(error){}
	defer func() {
		for _, ack := range accepted {
			if ack != nil {
				ack(fmt.Errorf("Qoder input was not confirmed"))
			}
		}
	}()
	send := func(update Followup) error {
		content, err := qoderContent(update.Prompt, update.ImagePaths)
		if err != nil {
			if update.Accepted != nil {
				update.Accepted(err)
			}
			return err
		}
		id := token()
		id = id[:8] + "-" + id[8:12] + "-4" + id[13:16] + "-8" + id[17:20] + "-" + id[20:]
		pending[id], accepted[id] = true, update.Accepted
		err = client.send(ctx, qoderScoped(object{"type": "user", "uuid": id, "parent_tool_use_id": nil, "priority": "next", "message": object{"role": "user", "content": content}}, session))
		if err == nil {
			in.inputSent(len(update.ImagePaths) > 0)
		} else if err != ctx.Err() {
			return fmt.Errorf("%w: Qoder input was not confirmed: %w", ErrExecutionUnknown, err)
		} else if len(pending) > 1 {
			// Cancellation won before this follow-up was submitted. Let the
			// stop path below interrupt the commands already in flight.
			delete(pending, id)
			return nil
		}
		return err
	}
	if err = send(Followup{Prompt: in.Prompt, ImagePaths: in.ImagePaths}); err != nil {
		return "", err
	}
	// Keep processing permission and lifecycle frames while set_model is
	// outstanding. Only its matching response can release the new input.
	current := in.Model
	followups := in.Followups
	var switching *Followup
	var changeID string
	var timeout <-chan time.Time
	submit := func(update Followup) error {
		if update.Selection == nil || update.Selection.Model == current {
			return send(update)
		}
		changeID = token()
		request := object{"subtype": "set_model", "model": update.Selection.Model}
		if !legacy {
			request["type"] = "set_model"
		}
		if err := client.send(ctx, qoderRequest(session, changeID, request)); err != nil {
			update.rejectSelection()
			return nil
		}
		switching, followups, timeout = &update, nil, time.After(10*time.Second)
		return nil
	}
	var lastResult object
	var inputErr error
	observationReady := false
	nativeID := session
	for {
		if len(pending) == 0 && lastResult != nil && switching == nil {
			select {
			case update := <-followups:
				if err = submit(update); err != nil {
					return "", err
				}
			default:
				if in.Seal == nil || in.Seal() {
					if in.observation && !observationReady {
						return "", errQoderObservationUnsupported
					}
					if inputErr != nil {
						return "", inputErr
					}
					if str(lastResult, "subtype") != "success" || lastResult["is_error"] == true {
						return "", fmt.Errorf("Qoder execution failed: %v", lastResult["errors"])
					}
					return str(lastResult, "result"), nil
				}
			}
			continue
		}
		select {
		case update := <-followups:
			if err = submit(update); err != nil {
				return "", err
			}
		case <-timeout:
			switching.rejectSelection()
			switching, followups, timeout = nil, in.Followups, nil
		case p := <-frames:
			if qoderDaemonFailed(p, session) {
				return "", fmt.Errorf("%w: Qoder daemon reported a stream failure", ErrExecutionUnknown)
			}
			if session != "" && str(p, "session_id") != session {
				continue
			}
			if sid := str(p, "session_id"); nativeID == "" && sid != "" {
				nativeID = sid
				if in.Native != nil {
					in.Native(sid)
				}
			}
			if sid := str(p, "session_id"); sid == "" || sid == nativeID {
				meter.receive(p)
			}
			switch str(p, "type") {
			case "control_response":
				response := obj(p, "response")
				if switching == nil || str(response, "request_id") != changeID {
					continue
				}
				update := *switching
				switching, followups, timeout = nil, in.Followups, nil
				if str(response, "subtype") != "success" {
					update.rejectSelection()
					continue
				}
				current = update.Selection.Model
				if err = send(update); err != nil {
					return "", err
				}
			case "system":
				if in.observation && str(p, "subtype") == "init" {
					tools, toolsPresent := p["tools"].([]any)
					servers, serversPresent := p["mcp_servers"].([]any)
					if !toolsPresent || !serversPresent || len(tools) > 0 || len(servers) > 0 || !strings.EqualFold(str(p, "model"), model) {
						return "", errQoderObservationUnsupported
					}
					observationReady = true
				}
			case "command_lifecycle":
				id, state := str(p, "command_uuid"), str(p, "state")
				if pending[id] && (state == "cancelled" || state == "discarded") {
					inputErr = fmt.Errorf("Qoder input was %s", state)
				}
				if ack := accepted[id]; ack != nil {
					if state == "cancelled" || state == "discarded" {
						ack(fmt.Errorf("Qoder input was %s", state))
					} else {
						ack(nil)
					}
					delete(accepted, id)
				}
				if state == "completed" || state == "cancelled" || state == "discarded" {
					delete(pending, id)
				}
			case "stream_event":
				delta := obj(obj(p, "event"), "delta")
				if str(delta, "type") == "text_delta" && in.Progress != nil {
					in.Progress(str(delta, "text"))
				}
			case "result":
				lastResult = p
			case "assistant", "user":
				qoderToolEvents(in, p)
			case "control_request":
				if in.observation {
					return "", errQoderObservationUnsupported
				}
				permissions.Add(1)
				go func(p object) { defer permissions.Done(); qoderPermission(ctx, client, in, session, p) }(p)
			}
		case <-ctx.Done():
			interrupt := object{"subtype": "interrupt", "cancel_queued": true}
			if !legacy {
				interrupt["type"] = "interrupt"
			}
			if err := client.Send(qoderRequest(session, "stop", interrupt)); err != nil {
				return "", fmt.Errorf("%w: Qoder stop request could not be sent", ErrExecutionUnknown)
			}
			stopTimeout := 5 * time.Second
			if !legacy {
				stopTimeout = 12 * time.Second
			}
			timer := time.NewTimer(stopTimeout)
			defer timer.Stop()
			stopConfirmed := legacy
			for !stopConfirmed || len(pending) > 0 {
				select {
				case p := <-frames:
					if session != "" && str(p, "session_id") != session {
						continue
					}
					if sid := str(p, "session_id"); sid == "" || sid == nativeID {
						meter.receive(p)
					}
					if response := obj(p, "response"); !legacy && str(p, "type") == "control_response" && str(response, "request_id") == "stop" {
						if str(response, "subtype") != "success" || len(array(obj(response, "response"), "still_queued")) > 0 {
							return "", fmt.Errorf("%w: Qoder did not confirm interruption of all inputs", ErrExecutionUnknown)
						}
						stopConfirmed = true
					}
					if str(p, "type") == "command_lifecycle" {
						state := str(p, "state")
						if state == "completed" || state == "cancelled" || state == "discarded" {
							delete(pending, str(p, "command_uuid"))
						}
					}
					if str(p, "type") == "control_request" {
						qoderPermission(ctx, client, in, session, p)
					}
				case <-timer.C:
					return "", fmt.Errorf("%w: Qoder stop confirmation timed out", ErrExecutionUnknown)
				case <-client.ended:
					return "", fmt.Errorf("%w: Qoder exited before stop confirmation", ErrExecutionUnknown)
				}
			}
			return "", ctx.Err()
		case <-client.ended:
			if !legacy {
				return "", fmt.Errorf("%w: Qoder daemon exited before completion", ErrExecutionUnknown)
			}
			return "", fmt.Errorf("%w: Qoder stream ended before completion: %s", ErrExecutionUnknown, client.stderr.String())
		}
	}
}

func qoderContent(text string, paths []string) ([]any, error) {
	content := []any{object{"type": "text", "text": text}}
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(file, (20<<20)+1))
		file.Close()
		if err != nil || len(data) > 20<<20 {
			return nil, fmt.Errorf("The attachment could not be read or is too large.")
		}
		content = append(content, object{"type": "image", "source": object{"type": "base64", "media_type": http.DetectContentType(data), "data": base64.StdEncoding.EncodeToString(data)}})
	}
	return content, nil
}

func qoderPermission(ctx context.Context, client *rpc, in Input, session string, p object) {
	request := obj(p, "request")
	subtype := str(request, "subtype")
	if subtype == "" {
		subtype = str(request, "type")
	}
	if subtype != "can_use_tool" {
		_ = client.Send(qoderScoped(object{"type": "control_response", "response": object{"subtype": "error", "request_id": str(p, "request_id"), "error": "Unsupported Qoder control request."}}, session))
		return
	}
	allowed := false
	name := str(request, "tool_name")
	internalName := name
	if name == "mcp_call" {
		internalName = str(obj(request, "input"), "toolName")
	}
	for _, tool := range in.Tools {
		if internalName == "mcp__yobo__"+tool.Name {
			allowed = true
		}
	}
	if !allowed && in.Approve != nil {
		raw, _ := json.Marshal(object{"toolCall": object{"title": name, "rawInput": request["input"], "_meta": object{"qoder": object{"toolName": name}}}})
		allowed = in.Approve(ctx, "session/request_permission", raw) == nil && ctx.Err() == nil
	}
	response := object{"behavior": "deny", "message": "Permission denied"}
	if allowed && ctx.Err() == nil {
		response = object{"behavior": "allow", "updatedInput": request["input"]}
	}
	if id := str(request, "tool_use_id"); id != "" {
		response["toolUseID"] = id
	}
	_ = client.Send(qoderScoped(object{"type": "control_response", "response": object{"subtype": "success", "request_id": str(p, "request_id"), "response": response}}, session))
}

func qoderToolEvents(in Input, p object) {
	if in.NativeEvent == nil {
		return
	}
	for _, v := range array(obj(p, "message"), "content") {
		item, _ := v.(map[string]any)
		kind, id, event := str(item, "type"), str(item, "id"), "item/started"
		if kind == "tool_result" {
			id, event = str(item, "tool_use_id"), "item/completed"
		} else if kind != "tool_use" {
			continue
		}
		label := "commandExecution"
		if strings.HasPrefix(str(item, "name"), "mcp__") {
			label = "mcpToolCall"
		}
		native := object{"id": id, "type": label, "name": item["name"], "input": item["input"], "content": item["content"]}
		if item["is_error"] == true {
			native["status"] = "failed"
		}
		raw, _ := json.Marshal(object{"item": native})
		in.NativeEvent(event, raw)
	}
}
