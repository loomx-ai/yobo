// Package enginetest supplies native-protocol subprocess fixtures shared by
// engine and application tests. It never starts a real provider or inference.
package enginetest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type object = map[string]any
type wire struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

func decode(raw json.RawMessage) object { v := object{}; _ = json.Unmarshal(raw, &v); return v }
func str(m object, k string) string     { v, _ := m[k].(string); return v }
func obj(m object, k string) object     { v, _ := m[k].(map[string]any); return v }
func array(m object, k string) []any    { v, _ := m[k].([]any); return v }

// Run is called by TestEngineProcess in each consuming test package.
func Run() {
	codexProcess()
	deepseekWebProcess()
	acpProcess()
	qoderStreamProcess()
	opencodeProcess()
}

type Fixture struct{ Dir, Path, Log string }

func New(t testing.TB, engine string) Fixture {
	t.Helper()
	dir := t.TempDir()
	logPath, path := filepath.Join(dir, "rpc.log"), filepath.Join(dir, "agent")
	if runtime.GOOS == "windows" {
		path = filepath.Join(dir, "yobo-fixture-"+engine+".exe")
		data, err := os.ReadFile(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0700); err != nil {
			t.Fatal(err)
		}
		return Fixture{Dir: dir, Path: path, Log: logPath}
	}
	script := "#!/bin/sh\ncase \"$1\" in\n--version) echo test; exit 0;;\nlogin) exit 0;;\nstatus) echo '{\"logged_in\":true}'; exit 0;;\nesac\n"
	if engine == "claude" {
		script += `if [ "$*" = "--cli auth status --json" ]; then echo '{"loggedIn":true}'; exit 0; fi` + "\n"
	}
	if engine == "devin" {
		script += `if [ "$*" = "auth status" ]; then echo 'Logged in'; exit 0; fi` + "\n"
	}
	if engine == "mimo" || engine == "kilo" {
		script += `if [ "$*" = "auth list --pure" ]; then echo '1 credential'; exit 0; fi` + "\n"
	}
	if engine == "codex" {
		script += fmt.Sprintf("printf '%%s\\n' \"$@\" > %q\nYOBO_FAKE_CODEX=1 exec %q -test.run=^TestEngineProcess$ -- %q\n", logPath+".args", os.Args[0], logPath)
	} else if engine == "opencode" {
		script += fmt.Sprintf("YOBO_FAKE_OPENCODE=1 exec %q -test.run=^TestEngineProcess$ -- %q \"$@\"\n", os.Args[0], logPath)
	} else {
		if engine == "deepseek" {
			script += fmt.Sprintf("if [ \"$2\" = web ]; then\nprintf '%%s\\n' \"$@\" > %q\nYOBO_FAKE_WEB=1 exec %q -test.run=^TestEngineProcess$ -- %q\nfi\n", logPath+".web.args", os.Args[0], logPath)
		}
		if engine == "qoder" {
			script += fmt.Sprintf("if [ \"$1\" != --acp ]; then\nprintf '%%s\\n' \"$@\" > %q\nYOBO_FAKE_QODER_SDK=1 YOBO_FAKE_QODER_TRANSPORT=\"$1\" exec %q -test.run=^TestEngineProcess$ -- %q\nfi\n", logPath+".sdk.args", os.Args[0], logPath+".sdk")
		}
		script += fmt.Sprintf("printf '%%s\\n' \"$@\" > %q\nYOBO_FAKE_ACP=1 exec %q -test.run=^TestEngineProcess$ -- %q %q\n", logPath+".acp.args", os.Args[0], engine, logPath)
	}
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return Fixture{Dir: dir, Path: path, Log: logPath}
}

func codexProcess() {
	if os.Getenv("YOBO_FAKE_CODEX") != "1" {
		return
	}
	logFile, err := os.OpenFile(os.Args[len(os.Args)-1], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	defer logFile.Close()
	fmt.Fprintln(logFile, "process")
	enc := json.NewEncoder(os.Stdout)
	send := func(v any) {
		if enc.Encode(v) != nil {
			os.Exit(3)
		}
	}
	notify := func(method, tid string, values object) {
		values["threadId"] = tid
		send(object{"method": method, "params": values})
	}
	finish := func(tid, status, text string) {
		notify("item/completed", tid, object{"item": object{"type": "agentMessage", "text": text}})
		notify("turn/completed", tid, object{"turn": object{"id": "turn-" + tid, "status": status}})
	}
	paired := []string{}
	holding := map[string]bool{}
	threads := 0
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var m wire
		if json.Unmarshal(scan.Bytes(), &m) != nil {
			os.Exit(4)
		}
		p := decode(m.Params)
		tid := str(p, "threadId")
		fmt.Fprintln(logFile, m.Method, tid)
		reply := func(result any) { send(object{"id": m.ID, "result": result}) }
		switch m.Method {
		case "initialize":
			reply(object{})
		case "initialized":
		case "thread/start":
			fmt.Fprintln(logFile, "thread-config", string(m.Params))
			threads++
			ephemeral := p["ephemeral"] == true && os.Getenv("YOBO_FAKE_CODEX_PERSISTENT") == ""
			reply(object{"thread": object{"id": fmt.Sprintf("thread-%d", threads), "ephemeral": ephemeral}})
		case "turn/start":
			fmt.Fprintln(logFile, "turn-input", string(m.Params))
			if _, exists := p["environments"]; exists {
				os.Exit(8)
			}
			prompt := str(array(p, "input")[0].(map[string]any), "text")
			if goal, _, ok := strings.Cut(prompt, "\nRequired context:"); ok {
				prompt = strings.TrimPrefix(goal, "Goal: ")
			}
			switch prompt {
			case "reject-schema":
				send(object{"id": m.ID, "error": object{"code": -32602, "message": "unsupported outputSchema"}})
				continue
			case "disconnect-before-start-reply":
				os.Exit(0)
			}
			reply(object{"turn": object{"id": "turn-" + tid}})
			notify("turn/started", tid, object{"turn": object{"id": "turn-" + tid}})
			switch prompt {
			case "stall-stdin":
				notify("item/agentMessage/delta", tid, object{"delta": "waiting"})
				time.Sleep(30 * time.Second)
			case "oversized-frame":
				notify("item/agentMessage/delta", tid, object{"delta": strings.Repeat("x", (4<<20)+1)})
			case "structured":
				message := func(method, id, phase, text string) {
					notify(method, tid, object{"item": object{"type": "agentMessage", "id": id, "phase": phase, "text": text}})
				}
				message("item/started", "one", "commentary", "")
				notify("item/agentMessage/delta", tid, object{"itemId": "one", "delta": "thinking"})
				message("item/completed", "one", "commentary", "thinking")
				message("item/started", "two", "final_answer", "")
				notify("item/agentMessage/delta", tid, object{"itemId": "two", "delta": `{"reply":"ok"}`})
				message("item/completed", "two", "final_answer", `{"reply":"ok"}`)
				message("item/completed", "one", "commentary", "thinking")
				notify("turn/completed", tid, object{"turn": object{"id": "turn-" + tid, "status": "completed"}})
			case "reasoning":
				value, exists := p["effort"]
				if !exists {
					value = "runtime-default"
				}
				finish(tid, "completed", fmt.Sprint(value))
			case "speed":
				finish(tid, "completed", str(p, "serviceTier"))
			case "paired":
				paired = append(paired, tid)
				if len(paired) == 2 {
					for _, id := range paired {
						notify("item/agentMessage/delta", id, object{"delta": id})
						send(object{"id": "tool-" + id, "method": "item/tool/call", "params": object{"threadId": id, "turnId": "turn-" + id, "tool": "shared_tool", "arguments": object{"thread": id}}})
					}
				}
			case "hold", "steer-hold":
				holding[tid] = true
				notify("item/agentMessage/delta", tid, object{"delta": "waiting"})
			case "blocked-tool":
				send(object{"id": "tool-" + tid, "method": "item/tool/call", "params": object{"threadId": tid, "tool": "shared_tool", "arguments": object{}}})
			default:
				if strings.HasPrefix(prompt, "approval:") {
					send(object{"id": "approval-" + tid, "method": strings.TrimPrefix(prompt, "approval:"), "params": object{"threadId": tid, "permissions": object{"network": object{"enabled": true}}}})
				} else {
					finish(tid, "completed", "quick-result")
				}
			}
		case "turn/settings/update":
			if str(p, "turnId") != "turn-"+tid || !holding[tid] {
				os.Exit(9)
			}
			fmt.Fprintln(logFile, "turn-settings", string(m.Params))
			switch str(p, "model") {
			case "missing":
				send(object{"id": m.ID, "error": object{"code": -32602, "message": "unknown model"}})
				continue
			case "at-completion":
				finish(tid, "completed", "initial result")
				delete(holding, tid)
				reply(object{"status": "targetUnavailable"})
				continue
			}
			reply(object{"status": "applied"})
		case "turn/steer":
			if str(p, "expectedTurnId") != "turn-"+tid {
				os.Exit(9)
			}
			reply(object{"turnId": "turn-" + tid})
			finish(tid, "completed", str(array(p, "input")[0].(map[string]any), "text"))
			delete(holding, tid)
		case "turn/interrupt":
			if str(p, "turnId") != "turn-"+tid {
				os.Exit(5)
			}
			reply(object{})
			finish(tid, "interrupted", "cancelled")
			delete(holding, tid)
			for id := range holding {
				finish(id, "completed", "survivor")
				delete(holding, id)
			}
		case "thread/unsubscribe":
			reply(object{"status": "unsubscribed"})
		case "config/read":
			reply(object{"config": object{}})
		case "model/list":
			fast := object{"id": "priority", "name": "Fast", "description": "Faster, increased usage"}
			ultrafast := object{"id": "ultrafast", "name": "Ultrafast", "description": "Lowest latency"}
			reply(object{"data": []any{
				object{
					"id": "test-model", "displayName": "Test Model", "isDefault": true,
					"serviceTiers": []any{fast, ultrafast}, "defaultReasoningEffort": "low",
					"supportedReasoningEfforts": []any{object{"reasoningEffort": "low", "description": "Fast"}, object{"reasoningEffort": "high", "description": "Thorough"}},
				},
				object{"id": "no-reasoning"},
				object{"id": "fast-only", "serviceTiers": []any{fast}},
			}, "nextCursor": nil})
		case "":
			var id string
			json.Unmarshal(m.ID, &id)
			if strings.HasPrefix(id, "tool-") {
				result := decode(m.Result)
				finish(strings.TrimPrefix(id, "tool-"), "completed", str(array(result, "contentItems")[0].(map[string]any), "text"))
			} else if strings.HasPrefix(id, "approval-") {
				finish(strings.TrimPrefix(id, "approval-"), "completed", string(m.Result))
			}
		default:
			os.Exit(6)
		}
	}
	os.Exit(0)
}

func acpProcess() {
	if os.Getenv("YOBO_FAKE_ACP") != "1" {
		return
	}
	engine, logPath := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
	profile := decode([]byte(os.Getenv("YOBO_TEST_ACP_PROFILE")))
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	defer logFile.Close()
	log := json.NewEncoder(logFile)
	log.Encode(object{"method": "test/process", "params": object{"pid": os.Getpid()}})
	var writeMu sync.Mutex
	write := json.NewEncoder(os.Stdout)
	send := func(v any) {
		writeMu.Lock()
		defer writeMu.Unlock()
		if write.Encode(v) != nil {
			os.Exit(3)
		}
	}
	type session struct {
		id, model, url, token, effort string
		ctx                           context.Context
		cancel                        context.CancelFunc
		wg                            sync.WaitGroup
		closeFails                    bool
		release                       chan struct{}
	}
	sessions := map[string]*session{}
	next := 0
	paired := 0
	pairReady := make(chan struct{})
	notify := func(sid, text string) {
		send(object{"method": "session/update", "params": object{"sessionId": sid, "update": object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": text}}}})
	}
	qoderConfig := func(s *session) []any {
		options := []any{object{"id": "model", "type": "select", "currentValue": s.model}}
		efforts := []string{}
		if s.model == "model-one" {
			efforts = []string{"high", "low", "none"}
		} else if s.model == "model-two" {
			efforts = []string{"high", "max"}
		}
		if len(efforts) != 0 {
			choices := []any{}
			for _, effort := range efforts {
				choices = append(choices, object{"value": effort, "name": effort})
			}
			options = append(options, object{"type": "select", "id": "reasoning_effort", "currentValue": s.effort, "options": choices})
		}
		return options
	}
	antigravityConfig := func(s *session) []any {
		config := []any{object{"id": "model", "currentValue": s.model, "options": []any{
			object{"value": "model-one", "name": "Model One"},
			object{"value": "model-two", "name": "Model Two"},
			object{"value": "orchestrator", "name": "Orchestrator (Test)"},
		}}}
		if s.model == "orchestrator" {
			return config
		}
		levels := []any{object{"value": "high", "name": "High"}}
		if s.model == "model-one" {
			levels = append(levels, object{"value": "low", "name": "Low"})
		}
		return append(config, object{"id": "thought_level", "currentValue": s.effort, "options": levels})
	}
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(make([]byte, 4096), 4<<20)
	for scan.Scan() {
		var m wire
		if json.Unmarshal(scan.Bytes(), &m) != nil {
			os.Exit(4)
		}
		log.Encode(m)
		p := decode(m.Params)
		reply := func(result any) { send(object{"id": m.ID, "result": result}) }
		sid := str(p, "sessionId")
		s := sessions[sid]
		switch m.Method {
		case "initialize":
			name := "qoder-cli"
			if engine == "deepseek" {
				name = "deepseek-harness-acp"
			} else if engine == "antigravity" {
				name = "Antigravity ACP Server"
			} else if engine != "qoder" {
				caps := object{"mcpCapabilities": object{"http": true}, "promptCapabilities": object{"image": true}}
				if profile["Stdio"] == true {
					delete(caps, "mcpCapabilities")
				}
				if profile["Close"] == true {
					caps["sessionCapabilities"] = object{"close": object{}}
				}
				reply(object{"protocolVersion": 1, "agentCapabilities": caps})
				continue
			}
			reply(object{"protocolVersion": 1, "agentInfo": object{"name": name}, "agentCapabilities": object{"sessionCapabilities": object{"close": object{}}, "mcpCapabilities": object{"http": true}, "promptCapabilities": object{"image": true}}})
		case "session/new":
			if os.Getenv("YOBO_TEST_ACP_AUTH") == "required" {
				send(object{"id": m.ID, "error": object{"code": -32000, "message": "Authentication required"}})
				continue
			}
			if filepath.Base(str(p, "cwd")) == "unconfirmed-session" {
				continue
			}
			next++
			sid = fmt.Sprintf("session-%d", next)
			ctx, cancel := context.WithCancel(context.Background())
			s = &session{id: sid, model: "auto", effort: "high", ctx: ctx, cancel: cancel, release: make(chan struct{})}
			if servers := array(p, "mcpServers"); len(servers) > 0 {
				server := servers[0].(map[string]any)
				s.url = str(server, "url")
				for _, v := range array(server, "headers") {
					header := v.(map[string]any)
					if str(header, "name") == "Authorization" {
						s.token = str(header, "value")
					}
				}
			}
			sessions[sid] = s
			// Let cancellation tests hold a session/new response after the
			// remote session exists, without changing the production interface.
			if _, err := os.Stat(logPath + ".hold-new"); err == nil {
				if err := os.WriteFile(logPath+".new-held", []byte(sid), 0600); err != nil {
					os.Exit(7)
				}
				for {
					if _, err := os.Stat(logPath + ".hold-new"); err != nil {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
			choices := []any{}
			for _, model := range []string{"model-one", "model-two"} {
				value, _ := json.Marshal([]string{"deepseek-official", model})
				choices = append(choices, object{"name": model, "value": string(value)})
			}
			if engine == "qoder" {
				reply(object{"sessionId": sid, "modes": object{"availableModes": []any{object{"id": "default"}, object{"id": "auto"}, object{"id": "yolo"}}}, "models": object{"currentModelId": "auto", "availableModels": []any{object{"modelId": "auto", "name": "Auto"}, object{"modelId": "model-one", "name": "One"}, object{"modelId": "model-two", "name": "Two"}}}, "configOptions": qoderConfig(s)})
			} else if engine == "antigravity" {
				s.model = "model-one"
				reply(object{"sessionId": sid, "models": object{"currentModelId": "model-one-high", "availableModels": []any{
					object{"modelId": "model-one-high"}, object{"modelId": "model-one-low"},
					object{"modelId": "model-two-high"}, object{"modelId": "orchestrator"},
				}}, "configOptions": antigravityConfig(s)})
			} else if engine != "deepseek" {
				model := str(profile, "Model")
				created := object{"sessionId": sid}
				if model == "" && (engine == "omp" || engine == "hermes") {
					created["models"] = object{"availableModels": []any{object{"modelId": "auto"}}}
				}
				if profile["Legacy"] == true {
					created["models"] = object{"currentModelId": "auto", "availableModels": []any{object{"modelId": model, "name": "One"}}}
				}
				if profile["Config"] == true {
					created["configOptions"] = []any{object{"id": "model", "category": "model", "currentValue": "auto", "options": []any{object{"name": "One", "value": model}}}}
				}
				reply(created)
			} else {
				reply(object{"sessionId": sid, "models": object{"availableModels": []any{object{"modelId": "auto", "name": "Auto"}}}, "configOptions": []any{object{"id": "model", "options": []any{object{"group": "deepseek-official", "options": choices}}}}})
			}
		case "session/set_mode":
			reply(object{})
		case "session/set_model":
			s.model = str(p, "modelId")
			if engine == "antigravity" && s.model == "model-one-low" {
				s.model, s.effort = "model-one", "low"
			}
			send(object{"method": "session/update", "params": object{"sessionId": sid, "update": object{"sessionUpdate": "config_option_update", "configOptions": qoderConfig(s)}}})
			reply(object{})
		case "session/set_config_option":
			if engine == "antigravity" {
				switch str(p, "configId") {
				case "model":
					s.model = str(p, "value")
				case "thought_level":
					s.effort = str(p, "value")
				}
				reply(object{"configOptions": antigravityConfig(s)})
				continue
			}
			if engine == "qoder" && str(p, "configId") == "reasoning_effort" {
				s.effort = str(p, "value")
				reply(object{"configOptions": qoderConfig(s)})
				continue
			}
			if engine != "deepseek" && str(p, "configId") == "model" {
				s.model = str(p, "value")
				reply(object{})
				continue
			}
			var route []string
			if json.Unmarshal([]byte(str(p, "value")), &route) != nil || len(route) != 2 {
				os.Exit(5)
			}
			s.model = route[1]
			reply(object{})
		case "session/prompt":
			if s.ctx.Err() != nil {
				s.wg.Wait()
				s.ctx, s.cancel = context.WithCancel(context.Background())
			}
			input := decode([]byte(str(array(p, "prompt")[0].(map[string]any), "text")))
			prompt, owner := str(input, "prompt"), str(input, "instructions")
			if prompt == "paired" {
				paired++
				if paired == 2 {
					close(pairReady)
				}
			}
			s.closeFails = prompt == "close-fails"
			s.wg.Add(1)
			go func(s *session, id json.RawMessage, prompt, owner string) {
				defer s.wg.Done()
				complete := func(reason string) { send(object{"id": id, "result": object{"stopReason": reason}}) }
				if prompt == "late-mimo-text" {
					notify(s.id, "first")
					complete("end_turn")
					time.Sleep(8 * time.Millisecond)
					notify(s.id, " last")
					return
				}
				if prompt == "metered" {
					usage := object{"inputTokens": 1000, "cachedReadTokens": 300, "cachedWriteTokens": 100, "outputTokens": 250, "thoughtTokens": 80, "totalTokens": 1250}
					send(object{"method": "session/update", "params": object{"sessionId": "another", "update": object{"sessionUpdate": "token_usage", "usage": usage}}})
					send(object{"method": "session/update", "params": object{"sessionId": s.id, "update": object{"sessionUpdate": "usage_update", "used": 9000, "size": 30000}}})
					notify(s.id, "metered")
					send(object{"id": id, "result": object{"stopReason": "end_turn", "usage": usage}})
					return
				}
				if prompt == "hold" || prompt == "steer-hold" {
					notify(s.id, "waiting")
					select {
					case <-s.ctx.Done():
						complete("cancelled")
					case <-s.release:
						notify(s.id, "INITIAL_RESULT")
						complete("end_turn")
					}
					return
				}
				if prompt == "paired" {
					select {
					case <-pairReady:
					case <-s.ctx.Done():
						complete("cancelled")
						return
					}
				}
				if prompt == "paired" || prompt == "call" {
					if profile != nil {
						send(object{"method": "session/update", "params": object{"sessionId": s.id, "update": object{"sessionUpdate": "agent_thought_chunk", "content": object{"type": "text", "text": "private"}}}})
						send(object{"method": "session/update", "params": object{"sessionId": s.id, "update": object{"sessionUpdate": "usage_update", "used": 100, "size": 2000}}})
					}
					notify("unrelated-session", "must-not-leak")
					notify(s.id, "begin:"+owner+";")
					call := func(method string, params object) (object, error) {
						body, _ := json.Marshal(object{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
						req, _ := http.NewRequestWithContext(s.ctx, "POST", s.url, bytes.NewReader(body))
						req.Header.Set("Authorization", s.token)
						response, err := http.DefaultClient.Do(req)
						if err != nil {
							return nil, err
						}
						defer response.Body.Close()
						var result object
						err = json.NewDecoder(response.Body).Decode(&result)
						return obj(result, "result"), err
					}
					catalog, err := call("tools/list", object{})
					if err != nil {
						complete("cancelled")
						return
					}
					tools := array(catalog, "tools")
					if len(tools) != 1 {
						os.Exit(6)
					}
					tool := str(tools[0].(map[string]any), "name")
					result, err := call("tools/call", object{"name": tool, "arguments": object{"owner": owner, "model": s.model, "session": s.id}})
					if err != nil {
						complete("cancelled")
						return
					}
					notify(s.id, str(array(result, "content")[0].(map[string]any), "text"))
				} else if strings.Contains(prompt, "Reply with CHAT-"+engine) {
					notify(s.id, "CHAT-")
					notify(s.id, engine)
				} else if prompt == "antigravity-selection" {
					notify(s.id, s.model+"/"+s.effort)
				} else if prompt == "NEW_DIRECTION" {
					notify(s.id, prompt)
				} else {
					notify(s.id, owner)
				}
				complete("end_turn")
			}(s, m.ID, prompt, owner)
		case "test/release":
			close(s.release)
		case "session/cancel":
			if s != nil {
				s.cancel()
			}
		case "session/close":
			if s == nil {
				reply(object{})
				continue
			}
			s.cancel()
			delete(sessions, sid)
			go func(s *session, id json.RawMessage) {
				s.wg.Wait()
				if s.closeFails {
					send(object{"id": id, "error": object{"code": -32000, "message": "cannot confirm close"}})
				} else {
					send(object{"id": id, "result": object{}})
				}
			}(s, m.ID)
		default:
			os.Exit(7)
		}
	}
	os.Exit(0)
}

func qoderStreamProcess() {
	if os.Getenv("YOBO_FAKE_QODER_SDK") != "1" {
		return
	}
	log, err := os.Create(os.Args[len(os.Args)-1])
	if err != nil {
		os.Exit(2)
	}
	defer log.Close()
	out := json.NewEncoder(os.Stdout)
	const session = "qoder-live-session"
	send := func(p object) { p["session_id"] = session; _ = out.Encode(p) }
	daemon := os.Getenv("YOBO_FAKE_QODER_TRANSPORT") == "--sdk"
	held := ""
	permissionInput := ""
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		p := decode(scanner.Bytes())
		_ = json.NewEncoder(log).Encode(p)
		request := obj(p, "request")
		reply := func(data object) object {
			return object{"type": "control_response", "response": object{"subtype": "success", "request_id": str(p, "request_id"), "response": data}}
		}
		if daemon {
			switch str(request, "type") {
			case "daemon.initialize":
				if request["daemon_protocol_version"] != float64(2) || str(obj(request, "auth"), "type") != "qodercli" {
					os.Exit(10)
				}
				_ = out.Encode(reply(object{"daemon_protocol_version": 2, "capabilities": []string{"multi_session_v2"}}))
				continue
			case "daemon.open_session":
				if str(request, "cwd") == "" || !slices.Contains(array(request, "worker_args"), any("--no-session-persistence")) {
					os.Exit(10)
				}
				send(reply(object{})) // the session ID is on the frame, not the payload
				continue
			case "daemon.shutdown":
				_ = out.Encode(reply(object{}))
				os.Exit(0)
			}
			if str(p, "session_id") != session {
				os.Exit(10)
			}
		}
		switch str(p, "type") {
		case "control_request":
			if str(request, "subtype") == "initialize" {
				if daemon {
					_ = out.Encode(object{"type": "control_response", "session_id": "unrelated-session", "response": object{"subtype": "error", "request_id": str(p, "request_id")}})
				}
				send(reply(object{"capabilities": []string{"msg_lifecycle_v1"}}))
			} else if str(request, "subtype") == "set_model" {
				if held == "" || (daemon && str(request, "type") != "set_model") {
					os.Exit(10)
				}
				if str(request, "model") == "missing" {
					send(object{"type": "control_response", "response": object{"subtype": "error", "request_id": str(p, "request_id")}})
					continue
				}
				send(reply(object{}))
			} else if str(request, "subtype") == "interrupt" {
				send(object{"type": "command_lifecycle", "command_uuid": held, "state": "cancelled"})
				if daemon {
					send(reply(object{"still_queued": []string{}}))
				}
				held = ""
			} else {
				os.Exit(9)
			}
		case "user":
			id := str(p, "uuid")
			if str(p, "priority") != "next" {
				os.Exit(8)
			}
			send(object{"type": "command_lifecycle", "command_uuid": id, "state": "queued"})
			content := array(obj(p, "message"), "content")
			text := str(content[0].(map[string]any), "text")
			if text == "permission" {
				permissionInput = id
				send(object{"type": "control_request", "request_id": "permission", "request": object{"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "qoder-tool", "input": object{"command": "test-command"}}})
				continue
			}
			if text == "steer-hold" {
				held = id
				send(object{"type": "stream_event", "event": object{"delta": object{"type": "text_delta", "text": "waiting"}}})
				continue
			}
			send(object{"type": "stream_event", "event": object{"delta": object{"type": "text_delta", "text": text}}})
			result := object{"type": "result", "subtype": "success", "result": text}
			if text == "metered" && os.Getenv("QODER_EXPOSE_TOKEN_USAGE") == "1" {
				send(object{"type": "assistant", "message": object{"id": "first", "usage": object{"total_tokens": 70}}})
				result["uuid"] = id
				result["usage"] = object{"input_tokens": 1000, "cache_read_input_tokens": 300, "cache_creation_input_tokens": 100, "output_tokens": 250, "reasoning_tokens": 80}
				send(result)
			}
			send(result)
			if held != "" {
				send(object{"type": "command_lifecycle", "command_uuid": held, "state": "completed"})
				held = ""
			}
			send(object{"type": "command_lifecycle", "command_uuid": id, "state": "completed"})
		case "control_response":
			response := obj(p, "response")
			if daemon && str(obj(response, "response"), "toolUseID") != "qoder-tool" {
				os.Exit(10)
			}
			send(object{"type": "result", "subtype": "success", "result": str(obj(response, "response"), "behavior")})
			send(object{"type": "command_lifecycle", "command_uuid": permissionInput, "state": "completed"})
		}
	}
	os.Exit(0)
}
