package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type acpServer struct {
	client                          *rpc
	dir, engine, identity, provider string
	// leases is protected by Host.acpMu, including model-catalog sessions.
	leases                      int
	mu                          sync.Mutex
	sessions                    map[string]*acpSession
	unhealthy                   error
	images                      bool
	isolated, canClose, httpMCP bool
}

type acpSession struct {
	meter         *acpMeter
	tools         map[string]bool
	mu            sync.Mutex
	ctx           context.Context
	progress      func(string)
	nativeEvent   func(string, json.RawMessage)
	output        strings.Builder
	textUpdates   chan struct{}
	closed        bool
	configOptions []any
	approve       func(context.Context, string, json.RawMessage) error
}

// acquireACP lazily creates one process per engine. Changing credentials or the
// executable never kills another bot: recycle only once all leases are released.
func (a *Host) acquireACP(ctx context.Context, engine string, info RuntimeInfo) (*acpServer, func(), error) {
	return a.acquireACPIn(ctx, engine, info, "")
}

func (a *Host) acquireACPIn(ctx context.Context, engine string, info RuntimeInfo, workdir string) (*acpServer, func(), error) {
	if _, ok := externalAgents[engine]; ok {
		server, err := a.startACP(ctx, engine, info, "", workdir)
		if err != nil {
			return nil, nil, err
		}
		return server, func() {
			server.client.Close()
			_ = os.RemoveAll(server.dir)
		}, nil
	}
	a.acpMu.Lock()
	defer a.acpMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := a.ctx.Err(); err != nil {
		return nil, nil, err
	}
	key := ""
	if engine == "deepseek" {
		key = a.runtimes.credential()
	}
	identity := hash(info.Path + "\x00" + info.Version + "\x00" + info.AuthMode + "\x00" + key)
	if a.acpServers == nil {
		a.acpServers = map[string]*acpServer{}
	}
	s := a.acpServers[engine]
	if s != nil {
		dead := false
		select {
		case <-s.client.ended:
			dead = true
		default:
		}
		s.mu.Lock()
		unhealthy := s.unhealthy
		s.mu.Unlock()
		if dead || identity != s.identity || unhealthy != nil {
			if !dead && s.leases != 0 {
				return nil, nil, fmt.Errorf("%s configuration has changed or the connection must be rebuilt. Wait for active sessions to finish.", engine)
			}
			s.client.Close()
			_ = os.RemoveAll(s.dir)
			delete(a.acpServers, engine)
			s = nil
		}
	}
	if s == nil {
		var err error
		s, err = a.startACP(ctx, engine, info, key, a.dataDir)
		if err != nil {
			return nil, nil, err
		}
		s.identity = identity
		a.acpServers[engine] = s
	}
	s.leases++
	return s, func() { a.acpMu.Lock(); s.leases--; a.acpMu.Unlock() }, nil
}

func (a *Host) startACP(ctx context.Context, engine string, info RuntimeInfo, key, workdir string) (*acpServer, error) {
	dir, err := os.MkdirTemp("", "yobo-"+engine+"-")
	if err != nil {
		return nil, err
	}
	s := &acpServer{dir: dir, engine: engine, sessions: map[string]*acpSession{}}
	var cmd *exec.Cmd
	switch engine {
	case "deepseek":
		cmd, s.provider, err = a.deepseekACPCommand(info, key, dir)
	case "antigravity":
		cmd = antigravityACPCommand(info.Path, a.runtimes.Path(), a.dataDir)
	default:
		args := []string{"--acp"}
		searchPath := a.runtimes.Path()
		if profile, ok := externalAgents[engine]; ok {
			args = profile.Args
			searchPath = deepseekPath(info.Path, searchPath)
			s.isolated = true
			if workdir == "" {
				workdir = dir
			}
		}
		cmd = exec.Command(info.Path, args...)
		cmd.Dir = workdir
		cmd.Env = append(os.Environ(), "PATH="+searchPath)
		cmd.Env = append(cmd.Env, externalAgents[engine].Env...)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	ready := make(chan struct{})
	client, err := startRPC(a.ctx, cmd, func(m wire) { <-ready; s.dispatch(m) })
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	s.client = client
	close(ready)
	initCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	err = s.initialize(initCtx)
	if err != nil {
		client.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return s, nil
}

func (s *acpServer) initialize(ctx context.Context) error {
	engine := s.engine
	capabilities := object{"session": object{"tokenUsage": object{}}}
	if engine == "antigravity" {
		capabilities["_meta"] = object{"antigravity": object{"turnUsage": true}}
	}
	raw, err := s.client.Call(ctx, "initialize", object{"protocolVersion": 1, "clientCapabilities": capabilities, "clientInfo": object{"name": "yobo", "version": "0.1.0"}})
	if err != nil {
		return err
	}
	want := "qoder-cli"
	switch engine {
	case "deepseek":
		want = "deepseek-harness-acp"
	case "antigravity":
		want = "Antigravity ACP Server"
	}
	result := decode(raw)
	caps := obj(result, "agentCapabilities")
	s.canClose = obj(obj(caps, "sessionCapabilities"), "close") != nil
	s.httpMCP = obj(caps, "mcpCapabilities")["http"] == true
	s.images = obj(caps, "promptCapabilities")["image"] == true
	if s.isolated {
		if result["protocolVersion"] != float64(1) || caps == nil {
			return fmt.Errorf("%s did not negotiate ACP version 1.", externalAgents[engine].Name)
		}
		return nil
	}
	if engine == "antigravity" && result["protocolVersion"] != float64(1) {
		return errors.New("Antigravity did not negotiate ACP version 1.")
	}
	if str(obj(result, "agentInfo"), "name") != want {
		return fmt.Errorf("%s ACP protocol identity verification failed.", engine)
	}
	if !s.canClose || !s.httpMCP {
		return fmt.Errorf("%s does not support session closing and HTTP MCP required for shared processes. Update the engine.", engine)
	}
	return nil
}

func (a *Host) closeACP() {
	a.acpMu.Lock()
	defer a.acpMu.Unlock()
	for engine, s := range a.acpServers {
		s.client.Close()
		_ = os.RemoveAll(s.dir)
		delete(a.acpServers, engine)
	}
}

func (s *acpServer) dispatch(m wire) {
	if len(m.ID) > 0 {
		if m.Method == "session/request_permission" {
			p := decode(m.Params)
			s.mu.Lock()
			session := s.sessions[str(p, "sessionId")]
			s.mu.Unlock()
			go func() {
				outcome := object{"outcome": "cancelled"}
				if session != nil {
					session.mu.Lock()
					active := !session.closed && session.ctx.Err() == nil
					permissionCtx := session.ctx
					call := obj(p, "toolCall")
					tool := str(obj(obj(call, "_meta"), "qoder"), "toolName")
					if s.engine == "qoder" && tool == "mcp_call" {
						// Newer Qoder ACP wraps MCP calls in a generic tool.
						tool = str(obj(call, "rawInput"), "toolName")
					}
					prefix := "mcp__yobo__"
					if s.engine == "antigravity" {
						tool, prefix = str(call, "name"), "mcp_yobo_"
					}
					internal := !s.isolated && strings.HasPrefix(tool, prefix) && session.tools[strings.TrimPrefix(tool, prefix)]
					session.mu.Unlock()
					if active && (internal || session.approve != nil) {
						for _, value := range array(p, "options") {
							option, _ := value.(map[string]any)
							if str(option, "kind") == "allow_once" {
								if (internal || session.approve(permissionCtx, m.Method, m.Params) == nil) && permissionCtx.Err() == nil {
									outcome = object{"outcome": "selected", "optionId": str(option, "optionId")}
								}
								break
							}
						}
					}
				}
				s.client.Reply(m.ID, object{"outcome": outcome})
			}()
		} else {
			_ = s.client.Send(object{"jsonrpc": "2.0", "id": m.ID, "error": object{"code": -32601, "message": "Client capability unavailable"}})
		}
		return
	}
	if m.Method != "session/update" {
		return
	}
	p := decode(m.Params)
	s.mu.Lock()
	session := s.sessions[str(p, "sessionId")]
	s.mu.Unlock()
	if session == nil {
		return
	}
	u := obj(p, "update")
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.closed || session.ctx.Err() != nil {
		return
	}
	session.meter.update(u)
	if kind := str(u, "sessionUpdate"); (kind == "tool_call" || kind == "tool_call_update") && session.nativeEvent != nil {
		session.nativeEvent(kind, m.Params)
	}
	if str(u, "sessionUpdate") == "config_option_update" {
		session.configOptions = array(u, "configOptions")
		return
	}
	if str(u, "sessionUpdate") != "agent_message_chunk" || str(obj(u, "content"), "type") != "text" {
		return
	}
	text := str(obj(u, "content"), "text")
	session.output.WriteString(text)
	if session.textUpdates != nil && text != "" {
		select {
		case session.textUpdates <- struct{}{}:
		default:
		}
	}
	if session.progress != nil {
		session.progress(text)
	}
}

// closeSession is scoped: never kill the shared process to cancel one bot.
// An unconfirmed close stops new work until existing leases have drained.
func (s *acpServer) closeSession(ctx context.Context, sid string) error {
	s.mu.Lock()
	session := s.sessions[sid]
	delete(s.sessions, sid)
	s.mu.Unlock()
	if session != nil {
		session.mu.Lock()
		session.closed = true
		session.mu.Unlock()
	}
	if s.isolated && !s.canClose {
		s.client.Close()
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := s.client.Call(ctx, "session/close", object{"sessionId": sid})
	if err != nil {
		s.mu.Lock()
		s.unhealthy = err
		s.mu.Unlock()
		return fmt.Errorf("%w: %s session closure was not confirmed: %v", ErrExecutionUnknown, s.engine, err)
	}
	return nil
}

func (s *acpServer) newSession(ctx context.Context, dir string, mcp []any) (object, error) {
	raw, err := s.client.Call(ctx, "session/new", object{"cwd": dir, "mcpServers": mcp})
	created := decode(raw)
	if err == nil && str(created, "sessionId") == "" {
		err = fmt.Errorf("%s did not return a session ID.", s.engine)
	}
	if err != nil {
		var auth rpcAuthRequiredError
		if s.isolated && errors.As(err, &auth) {
			return nil, errors.New(ExternalSetup(s.engine))
		}
		// A timed-out creation may still publish a remote session whose ID we
		// never received. Retire this connection after other sessions drain.
		s.mu.Lock()
		s.unhealthy = err
		s.mu.Unlock()
		return nil, err
	}
	return created, nil
}

func (a *Host) executeACP(ctx context.Context, engine string, info RuntimeInfo, in Input) (result string, resultErr error) {
	dir := in.Directory
	if dir == "" && ExternalSetup(engine) == "" {
		dir = a.dataDir
	}
	s, release, err := a.acquireACPIn(ctx, engine, info, dir)
	if err != nil {
		return "", err
	}
	defer release()
	if dir == "" {
		dir = s.dir
	}
	promptCtx, promptCancel := context.WithCancel(a.ctx)
	defer promptCancel()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	mcp := []any{}
	closeTools := func() {}
	if len(in.Tools) > 0 {
		if !s.httpMCP && !s.isolated {
			return "", fmt.Errorf("%s does not support HTTP MCP tools. Update the CLI.", engine)
		}
		url, token, closeServer, err := toolServer(ctx, in)
		if err != nil {
			return "", err
		}
		closeTools = closeServer
		if s.httpMCP {
			mcp = append(mcp, object{"type": "http", "name": "yobo", "url": url, "headers": []any{object{"name": "Authorization", "value": "Bearer " + token}}})
		} else {
			bridge, err := stdioToolServer(url, token)
			if err != nil {
				closeServer()
				return "", err
			}
			mcp = append(mcp, bridge)
		}
	}
	defer closeTools()
	// Retain the returned session ID even when the caller cancels during creation.
	setupParent := a.ctx
	if s.isolated {
		setupParent = ctx
	}
	setupCtx, setupCancel := context.WithTimeout(setupParent, 45*time.Second)
	defer setupCancel()
	created, err := s.newSession(setupCtx, dir, mcp)
	if err != nil {
		return "", err
	}
	sid := str(created, "sessionId")
	session := &acpSession{ctx: ctx, progress: in.Progress, nativeEvent: in.NativeEvent, configOptions: array(created, "configOptions"), approve: in.Approve}
	if engine == "mimo" {
		session.textUpdates = make(chan struct{}, 1)
	}
	if in.Usage != nil {
		session.meter = &acpMeter{}
	}
	session.tools = map[string]bool{}
	for _, tool := range in.Tools {
		session.tools[tool.Name] = true
	}
	s.mu.Lock()
	s.sessions[sid] = session
	s.mu.Unlock()
	defer func() {
		cancel()
		closeErr := s.closeSession(a.ctx, sid)
		session.meter.flush(in.Usage)
		if closeErr != nil {
			resultErr = errors.Join(resultErr, closeErr)
		}
		resultErr = s.client.shutdownError(a.ctx, resultErr)
	}()
	if in.Native != nil {
		in.Native(sid)
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = s.setApprovalMode(setupCtx, sid, in.ApprovalMode, created); err != nil {
		return "", err
	}
	if in.avatar && engine == "qoder" {
		in.Model = qoderAvatarModel(created)
	}
	if engine == "antigravity" {
		err = s.setAntigravitySelection(setupCtx, sid, created, in.Model, in.ReasoningEffort)
	} else {
		err = s.setModel(setupCtx, sid, in.Model, created)
	}
	if err != nil {
		return "", err
	}
	if engine == "qoder" && in.ReasoningEffort != "" {
		if err = s.setQoderEffort(setupCtx, sid, in.ReasoningEffort); err != nil {
			return "", err
		}
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	makeItems := func(text string, paths []string) ([]any, error) {
		prompt, _ := json.Marshal(object{"instructions": in.Instructions, "prompt": text})
		items := []any{object{"type": "text", "text": string(prompt)}}
		if len(paths) > 0 && !s.images {
			return nil, errors.New("This agent does not support image attachments.")
		}
		for _, path := range paths {
			file, err := os.Open(path)
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(io.LimitReader(file, (20<<20)+1))
			file.Close()
			if err != nil || len(data) > 20<<20 {
				return nil, errors.New("The attachment could not be read or is too large.")
			}
			items = append(items, object{"type": "image", "mimeType": http.DetectContentType(data), "data": base64.StdEncoding.EncodeToString(data)})
		}
		return items, nil
	}
	items, err := makeItems(in.Prompt, in.ImagePaths)
	if err != nil {
		return "", err
	}
	// Keep the prompt request alive until session/cancel or session/close settles;
	// cancelling the caller's context alone cannot stop a remote ACP turn.
	type reply struct {
		raw json.RawMessage
		err error
	}
	done := make(chan reply, 1)
	startPrompt := func(items []any, accepted func(error)) {
		go func() {
			sent := false
			raw, err := s.client.call(ctx, promptCtx, "session/prompt", object{"sessionId": sid, "prompt": items}, func() {
				sent = true
				in.inputSent(len(items) > 1)
				if accepted != nil {
					accepted(nil)
				}
			})
			if !sent && accepted != nil {
				accepted(err)
			}
			done <- reply{raw, err}
		}()
	}
	startPrompt(items, nil)
	current := in.selection()
	finished := false
	for {
		var update Followup
		if finished {
			select {
			case update = <-in.Followups:
			default:
				if in.Seal == nil || in.Seal() {
					session.mu.Lock()
					result = session.output.String()
					session.mu.Unlock()
					return result, nil
				}
				continue
			}
		} else {
			select {
			case <-ctx.Done():
				_ = s.client.Send(object{"jsonrpc": "2.0", "method": "session/cancel", "params": object{"sessionId": sid}})
				return "", ctx.Err()
			case answer := <-done:
				if answer.err != nil {
					var auth rpcAuthRequiredError
					if s.isolated && errors.As(answer.err, &auth) {
						return "", errors.New(ExternalSetup(engine))
					}
					return "", answer.err
				}
				response := decode(answer.raw)
				session.mu.Lock()
				session.meter.finishTurn(response)
				session.mu.Unlock()
				if reason := str(response, "stopReason"); reason != "end_turn" {
					return "", fmt.Errorf("%s execution did not complete: %s", engine, reason)
				}
				if session.textUpdates != nil {
					if err := waitForMiMoText(ctx, session.textUpdates); err != nil {
						return "", err
					}
				}
				finished = true
				continue
			}
		}
		items, err = makeItems(update.Prompt, update.ImagePaths)
		if next := update.Selection; err == nil && engine == "antigravity" && next != nil && *next != current {
			target := a.runtimes.resolveSelection(engine, *next)
			if target.Model == "" {
				target.Model = str(antigravityConfig(created, "model"), "currentValue")
			}
			if err := s.setAntigravitySelection(ctx, sid, created, target.Model, target.ReasoningEffort); err != nil {
				update.rejectSelection()
				continue
			}
			current = *next
		}
		if err != nil {
			if update.Accepted != nil {
				update.Accepted(err)
			}
			return "", err
		}
		// ACP followups wait for end_turn; never interrupt unsupported engines.
		session.mu.Lock()
		session.output.Reset()
		if session.meter != nil {
			session.meter.hasCumulative = false
		}
		session.mu.Unlock()
		finished = false
		startPrompt(items, update.Accepted)
	}
}

func waitForMiMoText(ctx context.Context, updates <-chan struct{}) error {
	const quiet = 75 * time.Millisecond
	idle := time.NewTimer(quiet)
	defer idle.Stop()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-updates:
			idle.Reset(quiet)
		case <-idle.C:
			return nil
		case <-deadline.C:
			return errors.New("MiMo Code kept streaming after the end of the turn.")
		}
	}
}

func (s *acpServer) setModel(ctx context.Context, sid, model string, created object) error {
	if model == "" {
		return nil
	}
	if s.isolated {
		if config := modelConfig(created); str(config, "id") != "" {
			if str(config, "currentValue") == model {
				return nil
			}
			_, err := s.client.Call(ctx, "session/set_config_option", object{"sessionId": sid, "configId": str(config, "id"), "value": model})
			return err
		}
	}
	if s.engine != "deepseek" {
		_, err := s.client.Call(ctx, "session/set_model", object{"sessionId": sid, "modelId": model})
		return err
	}
	// DeepSeek advertises opaque provider/model selectors. Use the returned value
	// verbatim, matching its documented route encoding to existing Bot model IDs.
	for _, value := range array(created, "configOptions") {
		option, _ := value.(map[string]any)
		if str(option, "id") != "model" {
			continue
		}
		for _, groupValue := range array(option, "options") {
			group, _ := groupValue.(map[string]any)
			if str(group, "group") != s.provider {
				continue
			}
			for _, choiceValue := range array(group, "options") {
				choice, _ := choiceValue.(map[string]any)
				var route []string
				selector := str(choice, "value")
				if json.Unmarshal([]byte(selector), &route) == nil && len(route) == 2 && route[0] == s.provider && route[1] == model {
					_, err := s.client.Call(ctx, "session/set_config_option", object{"sessionId": sid, "configId": "model", "value": selector})
					return err
				}
			}
		}
	}
	return errors.New("The selected model is unavailable for the current DeepSeek account. Select another model.")
}
