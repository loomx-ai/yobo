package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"yobo/server/internal/telemetry"
)

// One app-server belongs to the Host, not to a bot or an individual execution.
// A chat can keep its own ephemeral thread between turns on this process.
type codexServer struct {
	client        *rpc
	path, version string
	mu            sync.Mutex
	sessions      map[string]*codexSession
	idleChats     []idleCodexChat
}

// Keep only recent chats subscribed. The full conversation lives in Yobo.
const maxIdleCodexChats = 8

type idleCodexChat struct {
	thread, turn string
	epoch        uint64
	usage        telemetry.Usage
}

type codexSession struct {
	epoch           uint64
	newThread       bool
	baseline, total telemetry.Usage
	ctx             context.Context
	in              Input
	mu              sync.Mutex
	closed          bool
	turnID, final   string
	outputItemID    string
	commentaryID    string
	outputProgress  func(string)
	completed       bool
	done            chan object
	tools           sync.WaitGroup
}

func (a *Host) sharedCodex(ctx context.Context, info RuntimeInfo) (*codexServer, error) {
	a.codexMu.Lock()
	defer a.codexMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := a.ctx.Err(); err != nil {
		return nil, err
	}
	if s := a.codexServer; s != nil {
		select {
		case <-s.client.ended:
			s.client.Close()
			a.codexServer = nil
		default:
			if s.path != info.Path || s.version != info.Version {
				return nil, errors.New("The Codex installation has changed. Restart Yobo to use the new version.")
			}
			return s, nil
		}
	}
	s, err := a.launchCodex(ctx, info, a.dataDir, 4<<20)
	if err == nil {
		a.codexServer = s
	}
	return s, err
}

func (a *Host) launchCodex(ctx context.Context, info RuntimeInfo, dir string, frameLimit int) (*codexServer, error) {
	// Scope live model changes to Yobo's app-server, without editing the user's config.
	cmd := exec.Command(info.Path, "app-server", "--stdio", "-c", "features.step_model_switching=true")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+a.runtimes.Path())
	s := &codexServer{path: info.Path, version: info.Version, sessions: map[string]*codexSession{}}
	ready := make(chan struct{})
	client, err := startRPCWithLimit(a.ctx, cmd, func(m wire) { <-ready; s.dispatch(m) }, frameLimit)
	if err != nil {
		return nil, err
	}
	s.client = client
	close(ready)
	initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err = client.Call(initCtx, "initialize", object{"clientInfo": object{"name": "yobo", "version": "0.1.0"}, "capabilities": object{"experimentalApi": true}})
	if err == nil {
		err = client.Send(object{"method": "initialized", "params": object{}})
	}
	if err != nil {
		client.Close()
		return nil, err
	}
	return s, nil
}

func (a *Host) closeCodex() {
	a.codexMu.Lock()
	defer a.codexMu.Unlock()
	if a.codexServer != nil {
		a.codexServer.client.Close()
		a.codexServer = nil
	}
}

func (s *codexServer) dispatch(m wire) {
	p := decode(m.Params)
	s.mu.Lock()
	if m.Method == "thread/closed" {
		s.removeIdleChat(str(p, "threadId"), "")
	}
	session := s.sessions[str(p, "threadId")]
	s.mu.Unlock()
	if session != nil && session.handle(s.client, m, p) {
		return
	}
	if len(m.ID) > 0 {
		// Never execute a tool for an unknown, finished or unscoped thread.
		if m.Method == "item/tool/call" {
			s.client.Reply(m.ID, object{"contentItems": []any{object{"type": "inputText", "text": "The session has ended or does not exist."}}, "success": false})
		} else {
			s.client.Reply(m.ID, object{"decision": "decline", "permissions": object{}, "scope": "turn", "answers": object{}})
		}
	}
}

func (s *codexSession) handle(client *rpc, m wire, p object) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed && m.Method != "turn/completed" {
		return false
	}
	switch m.Method {
	case "thread/tokenUsage/updated":
		if s.in.Usage != nil && s.turnID != "" && str(p, "turnId") == s.turnID {
			s.total = codexUsage(obj(obj(p, "tokenUsage"), "total"))
			s.in.Usage("thread", codexDelta(s.total, s.baseline, s.newThread))
		}
	case "turn/started":
		s.turnID = str(obj(p, "turn"), "id")
	case "item/tool/call":
		s.tools.Add(1)
		go func() {
			defer s.tools.Done()
			name := str(p, "tool")
			allowed := false
			for _, tool := range s.in.Tools {
				if tool.Name == name {
					allowed = true
					break
				}
			}
			result := ""
			err := s.ctx.Err()
			if err == nil && (!allowed || s.in.Call == nil) {
				err = errors.New("This role is not authorized to use this tool.")
			}
			if err == nil {
				raw, _ := json.Marshal(p["arguments"])
				result, err = s.in.Call(s.ctx, name, raw)
			}
			if err != nil {
				result = err.Error()
			}
			client.Reply(m.ID, object{"contentItems": []any{object{"type": "inputText", "text": result}}, "success": err == nil})
		}()
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval":
		s.tools.Add(1)
		go func() {
			defer s.tools.Done()
			response := object{"decision": "decline"}
			if m.Method == "item/permissions/requestApproval" {
				response = object{"permissions": object{}, "scope": "turn"}
			}
			if s.in.Approve != nil && s.in.Approve(s.ctx, m.Method, m.Params) == nil && s.ctx.Err() == nil {
				response["decision"] = "accept"
				if m.Method == "item/permissions/requestApproval" {
					response = object{"permissions": p["permissions"], "scope": "turn"}
				}
			}
			client.Reply(m.ID, response)
		}()
	case "item/started", "item/completed":
		item := obj(p, "item")
		kind := str(item, "type")
		if m.Method == "item/completed" && kind == "imageGeneration" && s.in.generatedImage != nil {
			s.in.generatedImage(item)
		}
		if s.in.NativeEvent != nil && (kind == "commandExecution" || kind == "fileChange" || kind == "mcpToolCall" || kind == "webSearch" || kind == "imageView") {
			s.in.NativeEvent(m.Method, m.Params)
		}
		if kind == "agentMessage" {
			phase := str(item, "phase")
			isFinal := phase == "" || phase == "final_answer"
			if m.Method == "item/started" && phase == "commentary" {
				s.commentaryID = str(item, "id")
			}
			if m.Method == "item/started" && isFinal && s.in.OutputSchema != nil {
				s.outputItemID = str(item, "id")
				s.outputProgress = streamFinalReply(s.in.Progress)
			}
			if m.Method == "item/completed" {
				if isFinal {
					s.final = str(item, "text")
				}
				if phase == "commentary" && s.in.PublicUpdate != nil {
					s.in.PublicUpdate("interim", str(item, "text"))
				}
			}
		}
		if m.Method == "item/completed" && kind == "reasoning" && s.in.PublicUpdate != nil {
			var summary []string
			for _, part := range array(item, "summary") {
				if t, ok := part.(string); ok && t != "" {
					summary = append(summary, t)
				}
			}
			if len(summary) > 0 {
				s.in.PublicUpdate("reasoning", strings.Join(summary, "\n"))
			}
		}
	case "item/agentMessage/delta":
		if s.ctx.Err() == nil && s.in.Progress != nil {
			delta := str(p, "delta")
			if s.commentaryID != "" && s.commentaryID == str(p, "itemId") {
				break
			}
			if s.in.OutputSchema == nil {
				s.in.Progress(delta)
			} else if s.outputItemID != "" && s.outputItemID == str(p, "itemId") {
				s.outputProgress(delta)
			}
		}
	case "turn/completed":
		s.completed = true
		s.closed = true
		select {
		case s.done <- obj(p, "turn"):
		default:
		}
	default:
		return false
	}
	return true
}

// After wake, Codex can spend over a minute loading models, plugins and the
// shell environment. No user prompt is submitted until the separate turn/start.
const codexThreadStartTimeout = 2 * time.Minute

func (s *codexServer) startThread(ctx, host context.Context, params object) (string, error) {
	start, cancel := context.WithTimeout(ctx, codexThreadStartTimeout)
	defer cancel()
	type result struct {
		thread object
		err    error
	}
	ready := make(chan result)
	go func() {
		// A cancelled caller can leave immediately. Keep the reply alive briefly
		// beyond the deadline so a late thread can still be unsubscribed.
		reply, stop := context.WithTimeout(host, codexThreadStartTimeout+30*time.Second)
		defer stop()
		raw, err := s.client.call(start, reply, "thread/start", params, nil)
		thread := obj(decode(raw), "thread")
		select {
		case ready <- result{thread, err}:
		case <-start.Done():
			if tid := str(thread, "id"); tid != "" {
				s.unsubscribe(host, tid)
			}
		}
	}()
	var r result
	select {
	case r = <-ready:
	case <-start.Done():
	}
	tid := str(r.thread, "id")
	// The reply and deadline may become ready together.
	if err := start.Err(); err != nil {
		if tid != "" {
			s.unsubscribe(host, tid)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("Codex session creation timed out before the prompt was sent: %w", err)
		}
		return "", err
	}
	if r.err != nil {
		return "", r.err
	}
	if tid == "" {
		return "", errors.New("Codex did not return a session ID.")
	}
	if r.thread["ephemeral"] != true {
		s.unsubscribe(host, tid)
		return "", errors.New("Codex did not confirm an ephemeral thread.")
	}
	return tid, nil
}

func (a *Host) codex(ctx context.Context, info RuntimeInfo, in Input) (result string, resultErr error) {
	var s *codexServer
	var err error
	if in.generatedImage != nil {
		// Keep potentially large base64 image frames off the chat transport.
		s, err = a.launchCodex(ctx, info, in.Directory, 16<<20)
		if err == nil {
			defer s.client.Close()
		}
	} else {
		s, err = a.sharedCodex(ctx, info)
	}
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	session := &codexSession{ctx: ctx, in: in, done: make(chan object, 1)}
	if in.Usage != nil {
		session.epoch = telemetry.Epoch()
	}
	dynamic := []any{}
	for _, tool := range in.Tools {
		dynamic = append(dynamic, object{"name": tool.Name, "description": tool.Description, "inputSchema": tool.Schema})
	}
	dir := in.Directory
	if dir == "" {
		dir = a.dataDir
	}
	params := object{"cwd": dir, "ephemeral": true, "dynamicTools": dynamic, "developerInstructions": in.Instructions}
	for key, value := range codexApproval(in.ApprovalMode, false) {
		params[key] = value
	}
	if in.Model != "" {
		params["model"] = in.Model
	}
	tid, turnContext := "", in.Context
	// Never resume a stored thread, including checkpoints from older Yobo versions.
	// Ephemeral threads cannot roll back. Edits rebuild from the retained Yobo history.
	if cp := in.ChatCheckpoint; cp != nil && cp.ThreadID != "" && cp.TurnID != "" {
		s.mu.Lock()
		for _, prior := range s.idleChats {
			if prior.thread == cp.ThreadID && prior.turn == cp.TurnID && session.epoch != 0 && session.epoch == prior.epoch {
				session.baseline = prior.usage
			}
		}
		found := s.removeIdleChat(cp.ThreadID, cp.TurnID)
		s.mu.Unlock()
		if found {
			if cp.Rewind {
				s.unsubscribe(a.ctx, cp.ThreadID)
			} else {
				tid, turnContext = cp.ThreadID, cp.ResumeContext
			}
		}
	}
	if tid == "" {
		session.newThread = true
		tid, err = s.startThread(ctx, a.ctx, params)
		if err != nil {
			return "", err
		}
	}
	s.mu.Lock()
	s.sessions[tid] = session
	s.mu.Unlock()
	defer func() {
		cancel()
		keep := resultErr == nil && in.ChatCheckpoint != nil && in.ChatCheckpoint.Save != nil
		if e := s.cleanup(a.ctx, tid, session, keep); e != nil {
			resultErr = errors.Join(resultErr, e)
		}
		resultErr = s.client.shutdownError(a.ctx, resultErr)
	}()
	if in.Native != nil {
		in.Native(tid)
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	separateContext := codexSupportsTurnContext(info.Version)
	turnParams := object{"threadId": tid}
	setCodexTurnInput(turnParams, in.Prompt, turnContext, in.ImagePaths, separateContext)
	if in.OutputSchema != nil {
		turnParams["outputSchema"] = in.OutputSchema
	}
	for key, value := range codexApproval(in.ApprovalMode, true) {
		turnParams[key] = value
	}
	current := in.selection()
	initial := current
	if in.ChatCheckpoint != nil && tid == in.ChatCheckpoint.ThreadID {
		initial = a.runtimes.resolveSelection("codex", current)
	}
	setCodexSelection(turnParams, initial)
	// A slow thread must not consume the turn acknowledgement window. After
	// sending, retain the reply even on cancellation to get the ID for interrupt.
	replyCtx, stopReply := context.WithTimeout(a.ctx, 30*time.Second)
	deadline, _ := replyCtx.Deadline()
	startCtx, stopStart := context.WithDeadline(ctx, deadline)
	startSent := false
	raw, err := s.client.call(startCtx, replyCtx, "turn/start", turnParams, func() {
		startSent = true
		in.inputSent(len(in.ImagePaths) > 0)
	})
	stopStart()
	stopReply()
	if err != nil {
		in.inputSent(false)
		// Only cancellation before writing or a protocol rejection proves
		// that the turn never started. A partial write is still ambiguous.
		if !startSent && err == startCtx.Err() || errors.Is(err, errRPCInvalidParams) {
			return "", err
		}
		return "", fmt.Errorf("%w: turn start: %v", ErrExecutionUnknown, err)
	}
	session.mu.Lock()
	if id := str(obj(decode(raw), "turn"), "id"); id != "" {
		session.turnID = id
	}
	session.mu.Unlock()
	defer func() {
		if resultErr == nil && in.ChatCheckpoint != nil && in.ChatCheckpoint.Save != nil {
			session.mu.Lock()
			turnID := session.turnID
			session.mu.Unlock()
			if turnID != "" {
				in.ChatCheckpoint.Save(tid, turnID, result)
			}
		}
	}()
	var completed object
	for {
		var update Followup
		if completed != nil {
			if str(completed, "status") != "completed" {
				b, _ := json.Marshal(completed["error"])
				return "", fmt.Errorf("Codex execution did not complete: %s %s", str(completed, "status"), b)
			}
			select {
			case update = <-in.Followups:
			default:
				if in.Seal == nil || in.Seal() {
					session.mu.Lock()
					defer session.mu.Unlock()
					if in.OutputSchema != nil {
						final := strings.TrimSpace(session.final)
						if !strings.HasPrefix(final, "{") || !json.Valid([]byte(final)) {
							return "", errors.New("Codex did not return the requested structured final answer.")
						}
					}
					return session.final, nil
				}
				continue
			}
		} else {
			select {
			case update = <-in.Followups:
			case completed = <-session.done:
				continue
			case <-ctx.Done():
				return "", ctx.Err()
			case <-s.client.ended:
				return "", fmt.Errorf("%w: The Codex connection was interrupted: %s", ErrExecutionUnknown, s.client.stderr.String())
			}
		}
		callCtx, stop := context.WithTimeout(ctx, 30*time.Second)
		session.mu.Lock()
		ended, turnID := session.completed, session.turnID
		session.mu.Unlock()
		if !ended && update.Selection != nil && *update.Selection != current {
			// turn/steer has no model fields. Publish only when the user sends
			// a message, scoped to this turn and before delivering the input.
			settings := object{"threadId": tid, "turnId": turnID}
			setCodexSelection(settings, a.runtimes.resolveSelection("codex", *update.Selection))
			reply, changeErr := s.client.Call(callCtx, "turn/settings/update", settings)
			if changeErr == nil && str(decode(reply), "status") == "applied" {
				current = *update.Selection
			}
		}
		// The turn can finish while the settings request is in flight.
		session.mu.Lock()
		ended = session.completed
		if ended {
			session.closed, session.completed, session.final, session.outputItemID, session.commentaryID = false, false, "", "", ""
		}
		session.mu.Unlock()
		sent := func() { in.inputSent(len(update.ImagePaths) > 0) }
		if ended {
			// The old turn may have finished just before intake was sealed.
			if completed == nil {
				<-session.done
			}
			completed = nil
			if update.Selection != nil {
				current = *update.Selection
			}
			setCodexSelection(turnParams, a.runtimes.resolveSelection("codex", current))
			setCodexTurnInput(turnParams, update.Prompt, update.Context, update.ImagePaths, separateContext)
			var next json.RawMessage
			next, err = s.client.call(callCtx, callCtx, "turn/start", turnParams, sent)
			if id := str(obj(decode(next), "turn"), "id"); id != "" {
				session.mu.Lock()
				session.turnID = id
				session.mu.Unlock()
			}
		} else if update.Selection != nil && *update.Selection != current {
			stop()
			update.rejectSelection()
			continue
		} else {
			params := object{"threadId": tid, "expectedTurnId": turnID}
			setCodexTurnInput(params, update.Prompt, update.Context, update.ImagePaths, separateContext)
			_, err = s.client.call(callCtx, callCtx, "turn/steer", params, sent)
		}
		stop()
		if err != nil {
			in.inputSent(false)
		}
		if update.Accepted != nil {
			update.Accepted(err)
		}
		if err != nil {
			return "", fmt.Errorf("Additional input was not confirmed: %w", err)
		}
	}
}

func setCodexSelection(params object, selection ModelSelection) {
	delete(params, "model")
	delete(params, "effort")
	if selection.Model != "" {
		params["model"] = selection.Model
	}
	if selection.ReasoningEffort != "" {
		params["effort"] = selection.ReasoningEffort
	}
	// Explicit standard speed prevents a shared runtime from enabling Fast for other Bots.
	params["serviceTier"] = "default"
	if selection.ServiceTier != "" {
		params["serviceTier"] = selection.ServiceTier
	}
}

func codexSupportsTurnContext(version string) bool {
	var major, minor int
	if _, err := fmt.Sscanf(version, "codex-cli %d.%d.", &major, &minor); err != nil {
		return true
	}
	return major > 0 || minor >= 135
}

func setCodexTurnInput(params object, prompt, context string, images []string, separateContext bool) {
	delete(params, "additionalContext")
	if context != "" {
		if separateContext {
			params["additionalContext"] = object{"yobo_context": object{"kind": "untrusted", "value": context}}
		} else {
			prompt += "\n\nYobo reference data for this message:\n" + context
		}
	}
	input := []any{object{"type": "text", "text": prompt}}
	for _, path := range images {
		input = append(input, object{"type": "localImage", "path": path})
	}
	params["input"] = input
}

// Called with s.mu held. Only a matching tail can be claimed for another turn.
func (s *codexServer) removeIdleChat(thread, turn string) bool {
	for i, idle := range s.idleChats {
		if idle.thread == thread && (turn == "" || idle.turn == turn) {
			s.idleChats = append(s.idleChats[:i], s.idleChats[i+1:]...)
			return true
		}
	}
	return false
}

func (s *codexServer) cleanup(ctx context.Context, tid string, session *codexSession, keep bool) (resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	session.mu.Lock()
	turnID, completed := session.turnID, session.completed
	session.closed = true // Prevent new callbacks before waiting for tools.
	session.mu.Unlock()
	if turnID != "" && !completed {
		if _, err := s.client.Call(ctx, "turn/interrupt", object{"threadId": tid, "turnId": turnID}); err != nil && ctx.Err() == nil {
			log.Printf("Codex interrupt %s: %v", tid, err)
		}
		select {
		case <-session.done:
		case <-s.client.ended:
			resultErr = fmt.Errorf("%w: Codex connection ended before stop confirmation", ErrExecutionUnknown)
		case <-ctx.Done():
			resultErr = fmt.Errorf("%w: Codex interrupt confirmation: %v", ErrExecutionUnknown, ctx.Err())
			log.Printf("Codex interrupt confirmation %s: %v", tid, ctx.Err())
		}
	}
	// All local side effects must stop before releasing the Worker's lock.
	session.tools.Wait()
	s.mu.Lock()
	delete(s.sessions, tid)
	if keep && completed && turnID != "" {
		s.idleChats = append(s.idleChats, idleCodexChat{thread: tid, turn: turnID, epoch: session.epoch, usage: session.total})
		if len(s.idleChats) <= maxIdleCodexChats {
			s.mu.Unlock()
			return resultErr
		}
		tid = s.idleChats[0].thread
		s.idleChats = s.idleChats[1:]
	}
	s.mu.Unlock()
	s.unsubscribe(ctx, tid)
	return resultErr
}

func (s *codexServer) unsubscribe(ctx context.Context, tid string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := s.client.Call(ctx, "thread/unsubscribe", object{"threadId": tid}); err != nil && ctx.Err() == nil {
		log.Printf("Codex unsubscribe %s: %v", tid, err)
	}
}
