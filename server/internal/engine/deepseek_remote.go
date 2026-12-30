package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// DeepSeek's application uses Session Remote HTTP calls and remote.mux streams,
// rather than ACP. Each interactive Run owns its Web host and MCP credentials.
type deepseekRemoteClient struct {
	origin       string
	cookie       string
	http         *http.Client
	provider     string
	defaultModel string
	legacyPage   bool
}

func (c *deepseekRemoteClient) call(ctx context.Context, method string, args object) (object, error) {
	id := token()
	body, err := json.Marshal(object{"type": "client-request", "rpcId": id, "method": method, "payload": object{"args": args}})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.origin+"/api/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", c.cookie)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if method == "session/events" && res.StatusCode == http.StatusNotFound {
		c.legacyPage = true
		return c.call(ctx, "session/page", args)
	}
	var envelope struct {
		Type   string `json:"type"`
		ID     string `json:"rpcId"`
		Result struct {
			OK    bool                           `json:"ok"`
			Value object                         `json:"value"`
			Error struct{ Code, Message string } `json:"error"`
		} `json:"result"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&envelope)
	if res.StatusCode != http.StatusOK || decodeErr != nil || envelope.Type != "server-response" || envelope.ID != id {
		return nil, fmt.Errorf("DeepSeek %s returned an invalid Session Remote response (HTTP %d, type %q, correlation %t).", method, res.StatusCode, envelope.Type, envelope.ID == id)
	}
	if !envelope.Result.OK {
		return nil, fmt.Errorf("DeepSeek %s: %s", envelope.Result.Error.Code, envelope.Result.Error.Message)
	}
	return envelope.Result.Value, nil
}

func (a *Host) startDeepSeekRemote(ctx context.Context, info RuntimeInfo, in Input, mcpURL, mcpToken string) (*deepseekRemoteClient, func() error, error) {
	dir, err := os.MkdirTemp("", "yobo-deepseek-remote-")
	if err != nil {
		return nil, nil, err
	}
	key := a.runtimes.credential()
	provider, defaultModel := deepseekRoute(info, key, "")
	model := in.Model
	if model == "" {
		model = defaultModel
	}
	patch := fmt.Sprintf("- id: agent-default-model\n  config:\n    provider: %q\n    model: %q\n", provider, model)
	if in.ReasoningEffort != "" {
		patch += fmt.Sprintf("    reasoningEffort: %q\n", in.ReasoningEffort)
	}
	// Yobo owns scheduling. A temporary Web host must not deliver the user's
	// DeepSeek application's persisted reminders a second time.
	patch += "- id: schedule\n  disabled: true\n"
	patch += deepseekSessionPatch(dir)
	// session/selectModel also saves a profile default when configEditor
	// is available. Keep selection local to this private web process.
	patch += "- id: config-editor\n  disabled: true\n"
	if mcpURL != "" {
		patch += fmt.Sprintf("- insert:\n    - id: yobo-mcp\n      name: '@deepseek-ai/dsh-mcp-client'\n      config:\n        transport: streamable-http\n        serverName: yobo\n        url: %q\n        headers:\n          Authorization: %q\n        failOnStartupError: true\n        toolCallTimeoutMs: 1800000\n", mcpURL, "Bearer "+mcpToken)
	}
	path := filepath.Join(dir, "web.yml")
	if err = os.WriteFile(path, []byte(patch), 0600); err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	// Preserve the user's Web profile, tools, credentials and configuration. The
	// invocation patch selects only this process's model and private tool bridge.
	// Execute owns graceful shutdown, including when Host.Close cancels its context.
	cmd := runtimeCommand(context.Background(), info.Path, "--profile", "web", "--patch", path, "--no-open", "--host", "127.0.0.1", "--port", "0")
	cmd.Dir = a.dataDir
	cmd.Env = append(os.Environ(), "PATH="+deepseekPath(info.Path, a.runtimes.Path()))
	if key != "" {
		cmd.Env = append(cmd.Env, "DEEPSEEK_API_KEY="+key)
	}
	stderr := &boundedBuffer{}
	cmd.Stderr = stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	if err = cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	ready, ended := make(chan string, 1), make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 4096), 4<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "dsh web: http://127.0.0.1:") {
				select {
				case ready <- strings.TrimPrefix(line, "dsh web: "):
				default:
				}
			}
		}
		_ = cmd.Wait()
		close(ended)
	}()
	var once sync.Once
	var closeErr error
	closeProcess := func() error {
		once.Do(func() {
			select {
			case <-ended:
				closeErr = ErrExecutionUnknown
			default:
			}
			_ = cmd.Terminate()
			select {
			case <-ended:
			case <-time.After(1500 * time.Millisecond):
				closeErr = ErrExecutionUnknown
				_ = cmd.Kill()
				<-ended
			}
			_ = cmd.Kill()
			if runtime.GOOS == "windows" && !cmd.Exited() {
				closeErr = ErrExecutionUnknown
			}
			_ = os.RemoveAll(dir)
		})
		return closeErr
	}
	failed := func(err error) (*deepseekRemoteClient, func() error, error) {
		return nil, nil, errors.Join(err, closeProcess())
	}
	setup, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var authenticatedURL string
	select {
	case authenticatedURL = <-ready:
	case <-ended:
		return failed(errors.New("DeepSeek Web host exited before becoming ready."))
	case <-setup.Done():
		return failed(setup.Err())
	}
	u, err := url.Parse(authenticatedURL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return failed(errors.New("DeepSeek returned an invalid local host address."))
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequestWithContext(setup, "GET", authenticatedURL, nil)
	res, err := client.Do(req)
	if err != nil {
		return failed(errors.New("Unable to authenticate with the local DeepSeek host."))
	}
	res.Body.Close()
	cookies := res.Cookies()
	if res.StatusCode != http.StatusSeeOther || len(cookies) == 0 {
		return failed(errors.New("DeepSeek host authentication failed."))
	}
	c := &deepseekRemoteClient{origin: "http://" + u.Host, cookie: cookies[0].Name + "=" + cookies[0].Value, http: client,
		provider: provider, defaultModel: defaultModel}
	return c, func() error { client.CloseIdleConnections(); return closeProcess() }, nil
}

func deepseekPrompt(text string, paths []string) ([]any, error) {
	content := []any{object{"type": "text", "text": text}}
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, (20<<20)+1))
		f.Close()
		if err != nil || len(data) > 20<<20 {
			return nil, errors.New("The attachment could not be read or is too large.")
		}
		content = append(content, object{"type": "image", "mediaType": http.DetectContentType(data), "data": base64.StdEncoding.EncodeToString(data)})
	}
	return content, nil
}

func (a *Host) deepseekRemote(ctx context.Context, info RuntimeInfo, in Input) (result string, resultErr error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopHost := context.AfterFunc(a.ctx, cancel)
	defer stopHost()
	mcpURL, mcpToken := "", ""
	if len(in.Tools) > 0 {
		var closeTools func()
		var err error
		mcpURL, mcpToken, closeTools, err = toolServer(ctx, in)
		if err != nil {
			return "", err
		}
		defer closeTools()
	}
	c, closeProcess, err := a.startDeepSeekRemote(ctx, info, in, mcpURL, mcpToken)
	if err != nil {
		return "", err
	}
	defer func() {
		closeErr := closeProcess()
		// The durable journal has already confirmed a successful turn. A
		// timeout stopping its temporary server does not invalidate it.
		if resultErr != nil {
			resultErr = errors.Join(resultErr, closeErr)
		}
	}()
	dir := in.Directory
	if dir == "" {
		dir = a.dataDir
	}
	created, err := c.call(ctx, "session/create", object{"request": object{"cwd": dir}})
	if err != nil {
		return "", err
	}
	sid := str(created, "sessionId")
	if sid == "" {
		return "", errors.New("DeepSeek did not return a session ID.")
	}
	if in.Native != nil {
		in.Native(sid)
	}
	streamCtx, stopStreams := context.WithCancel(ctx)
	defer stopStreams()
	events, closeStreams, err := c.streams(streamCtx, sid)
	if err != nil {
		return "", err
	}
	defer closeStreams()
	pending := map[string]bool{}
	send := func(text string, images []string, mode string) error {
		content, err := deepseekPrompt(text, images)
		if err != nil {
			return err
		}
		requestID := token()
		pending[requestID] = true
		raw, err := c.call(ctx, "session/prompt", object{"request": object{"sessionId": sid, "requestId": requestID, "mode": mode, "content": content}})
		if err == nil && raw["accepted"] != true {
			err = errors.New("DeepSeek did not accept the message.")
		}
		if err == nil {
			in.inputSent(len(images) > 0)
		}
		return err
	}
	prompt, _ := json.Marshal(object{"instructions": in.Instructions, "prompt": in.Prompt})
	if err = send(string(prompt), in.ImagePaths, "queue"); err != nil {
		return "", err
	}
	current := in.Model
	steer := func(update Followup) error {
		if next := update.Selection; next != nil && next.Model != current {
			model := next.Model
			if model == "" {
				model = c.defaultModel
			}
			reply, err := c.call(ctx, "session/selectModel", object{"request": object{"sessionId": sid, "provider": c.provider, "model": model}})
			if err != nil || str(obj(reply, "selected"), "model") != model {
				update.rejectSelection()
				return nil
			}
			current = next.Model
		}
		err := send(update.Prompt, update.ImagePaths, "steer")
		if update.Accepted != nil {
			update.Accepted(err)
		}
		return err
	}
	var permissions sync.WaitGroup
	defer func() { cancel(); permissions.Wait() }()
	cancelSession := func() error {
		stopCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_, _ = c.call(stopCtx, "session/cancel", object{"request": object{"sessionId": sid}})
		return ctx.Err()
	}
	idle := false
	cursor := -1.0
	for {
		select {
		case <-ctx.Done():
			return "", cancelSession()
		case update := <-in.Followups:
			if err := steer(update); err != nil {
				return "", err
			}
		case frame, ok := <-events:
			if ctx.Err() != nil {
				return "", cancelSession()
			}
			if !ok {
				return "", errors.New("DeepSeek Session Remote stream disconnected.")
			}
			if str(frame, "type") == "waterfall" {
				permissions.Add(1)
				go func() { defer permissions.Done(); c.answer(ctx, in, sid, frame) }()
				continue
			}
			deepseekNativeEvent(in, frame)
			if str(frame, "type") == "snapshot" {
				deepseekPageUsage(in.Usage, frame)
				if seq, ok := frame["cursor"].(float64); ok && seq > cursor {
					cursor = seq
				}
			}
			if str(frame, "type") == "assistant-stream" {
				chunk := obj(obj(frame, "frame"), "chunk")
				if str(chunk, "type") == "text-delta" && in.Progress != nil {
					in.Progress(str(chunk, "text"))
				}
			}
			if str(frame, "type") == "event" {
				event := obj(frame, "event")
				deepseekEventUsage(in.Usage, event)
				if seq, ok := event["seq"].(float64); ok && seq > cursor {
					cursor = seq
				}
				if str(event, "type") == "user/message" {
					delete(pending, str(obj(obj(event, "data"), "source"), "rpcId"))
				}
			}
			if str(frame, "type") == "emit" {
				args := array(frame, "args")
				if len(args) > 1 && args[0] == sid {
					if str(frame, "event") == "api-session/status" {
						idle = args[1] == false
					}
					if str(frame, "event") == "api-session/error" {
						return "", errors.New("DeepSeek execution failed.")
					}
				}
			}
		}
		if !idle || len(pending) != 0 {
			continue
		}
		// The event and journal streams are independent. Read the durable tail
		// before sealing so a delayed status cannot finish a newer turn.
		method := "session/events"
		if c.legacyPage {
			method = "session/page"
		}
		page, err := c.call(ctx, method, object{"request": object{"address": object{"kind": "session", "sessionId": sid}, "throughSeq": cursor, "maxMessages": 50}})
		if err != nil {
			return "", err
		}
		deepseekPageUsage(in.Usage, page)
		finished, err := deepseekTurnFinished(page)
		if err != nil {
			return "", err
		}
		if !finished {
			continue
		}
		// A rejected switch does not produce another session event.
		for len(pending) == 0 {
			select {
			case update := <-in.Followups:
				if err := steer(update); err != nil {
					return "", err
				}
			default:
				if in.Seal == nil || in.Seal() {
					return deepseekResult(page), nil
				}
			}
		}
	}
}

func deepseekTurnFinished(page object) (bool, error) {
	lastStart, lastEnd := -1.0, -1.0
	var reason object
	for _, value := range array(page, "records") {
		record, _ := value.(map[string]any)
		event := obj(record, "event")
		seq, _ := event["seq"].(float64)
		if str(event, "type") == "turn/start" && seq > lastStart {
			lastStart = seq
		}
		if str(event, "type") == "turn/end" && seq > lastEnd {
			lastEnd, reason = seq, obj(obj(event, "data"), "reason")
		}
	}
	if lastEnd < 0 || lastEnd < lastStart {
		return false, nil
	}
	if str(reason, "kind") != "completed" {
		return false, fmt.Errorf("DeepSeek execution ended: %s", str(reason, "kind"))
	}
	return true, nil
}

func deepseekResult(wait object) string {
	records := array(wait, "records")
	for i := len(records) - 1; i >= 0; i-- {
		value := records[i]
		record, _ := value.(map[string]any)
		event := obj(record, "event")
		if str(event, "type") != "assistant/message" {
			continue
		}
		var text strings.Builder
		for _, value := range array(obj(obj(event, "data"), "message"), "content") {
			block, _ := value.(map[string]any)
			if str(block, "type") == "text" {
				text.WriteString(str(block, "text"))
			}
		}
		if text.Len() > 0 {
			return text.String()
		}
	}
	return ""
}

func deepseekNativeEvent(in Input, frame object) {
	if in.NativeEvent == nil || str(frame, "type") != "event" {
		return
	}
	event := obj(frame, "event")
	data := obj(event, "data")
	update := object{"toolCallId": str(data, "callId"), "status": "in_progress"}
	name := "tool_call"
	switch str(event, "type") {
	case "tool/call":
		update["title"] = str(data, "name")
	case "tool/result":
		name = "tool_call_update"
		message := obj(data, "message")
		callID := str(message, "toolCallId")
		if callID == "" {
			// Earlier Web sessions used callId on the result message.
			callID = str(message, "callId")
		}
		update["toolCallId"] = callID
		update["status"] = "completed"
		if message["isError"] == true {
			update["status"] = "failed"
		}
		if text := deepseekToolText(message); text != "" {
			update["content"] = text
		}
	default:
		return
	}
	raw, _ := json.Marshal(object{"update": update})
	in.NativeEvent(name, raw)
}

func deepseekToolText(message object) string {
	var parts []string
	for _, value := range array(message, "content") {
		block, _ := value.(map[string]any)
		if text := str(block, "text"); str(block, "type") == "text" && text != "" {
			parts = append(parts, text)
		}
	}
	text := strings.Join(parts, "\n")
	// Keep the escaped JSON below the native tool record limit.
	const maxResultRunes = 2048
	runes := 0
	for offset := range text {
		if runes == maxResultRunes {
			return text[:offset] + "…"
		}
		runes++
	}
	return text
}

func (c *deepseekRemoteClient) streams(ctx context.Context, sid string) (<-chan object, func(), error) {
	config, err := websocket.NewConfig(strings.Replace(c.origin, "http:", "ws:", 1)+"/api/remote.mux", c.origin)
	if err != nil {
		return nil, nil, err
	}
	config.Header.Set("Cookie", c.cookie)
	ws, err := config.DialContext(ctx)
	if err != nil {
		return nil, nil, errors.New("Unable to connect to DeepSeek Session Remote streams.")
	}
	ws.MaxPayloadBytes = 32 << 20
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	closeStreams := func() { stop(); ws.Close() }
	for id, endpoint := range map[string]string{"events": "$events", "session": "session/follow"} {
		args := object{}
		if id == "session" {
			args["request"] = object{"address": object{"kind": "session", "sessionId": sid}, "assistantStream": true}
		}
		if err = websocket.JSON.Send(ws, object{"type": "open", "streamId": id, "endpoint": endpoint, "payload": object{"args": args}}); err != nil {
			closeStreams()
			return nil, nil, err
		}
	}
	frames := make(chan object, 64)
	ready := make(chan struct{})
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer close(frames)
		defer ws.Close()
		clientID := ""
		snapshot := false
		announced := false
		for {
			var envelope object
			if websocket.JSON.Receive(ws, &envelope) != nil || str(envelope, "type") != "item" {
				return
			}
			frame := obj(envelope, "value")
			if str(frame, "type") == "ready" {
				clientID = str(frame, "clientId")
			}
			if str(frame, "type") == "snapshot" {
				snapshot = true
			}
			if !announced && clientID != "" && snapshot {
				close(ready)
				announced = true
			}
			if str(frame, "type") == "waterfall" {
				frame["clientId"] = clientID
			}
			select {
			case frames <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	select {
	case <-ready:
	case <-readerDone:
		closeStreams()
		return nil, nil, errors.New("DeepSeek Session Remote streams disconnected during setup.")
	case <-ctx.Done():
		closeStreams()
		return nil, nil, ctx.Err()
	case <-time.After(15 * time.Second):
		closeStreams()
		return nil, nil, errors.New("DeepSeek Session Remote streams did not become ready.")
	}
	return frames, closeStreams, nil
}

func (c *deepseekRemoteClient) answer(ctx context.Context, in Input, sid string, frame object) {
	outcome := object{"kind": "next"}
	if str(frame, "agentId") == sid && str(frame, "event") == "approval/request" {
		request := obj(frame, "request")
		value := "rejected"
		internal := false
		for _, tool := range in.Tools {
			if str(request, "toolName") == tool.Name || str(request, "toolName") == "mcp__yobo__"+tool.Name {
				internal = true
			}
		}
		raw, _ := json.Marshal(request)
		if internal || (in.Approve != nil && in.Approve(ctx, "approval/request", raw) == nil) {
			value = "allowed-once"
		}
		if ctx.Err() != nil {
			value = "cancelled"
		}
		outcome = object{"kind": "result", "value": value}
	}
	_, _ = c.call(ctx, "$events/result", object{"clientId": frame["clientId"], "eventId": frame["eventId"], "outcome": outcome})
}
