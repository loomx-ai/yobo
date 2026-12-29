package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"yobo/server/internal/process"
)

type object = map[string]any

var errRPCInvalidParams = errors.New("Invalid RPC parameters")

type rpcAuthRequiredError string

func (err rpcAuthRequiredError) Error() string { return string(err) }

type wire struct {
	Raw    json.RawMessage `json:"-"`
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}
type rpc struct {
	closeOnce sync.Once
	cmd       *process.Command
	in        *os.File
	writing   chan struct{}
	mu        sync.Mutex
	pending   map[string]chan wire
	next      int
	ended     chan struct{}
	onEvent   func(wire)
	stderr    *boundedBuffer
}
type boundedBuffer struct {
	mu   sync.Mutex
	data []byte
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > 16384 {
		b.data = b.data[len(b.data)-16384:]
	}
	return len(p), nil
}
func (b *boundedBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return string(b.data) }
func startRPC(ctx context.Context, cmd *exec.Cmd, callback func(wire)) (*rpc, error) {
	return startRPCWithLimit(ctx, cmd, callback, 4<<20)
}

func startRPCWithLimit(ctx context.Context, command *exec.Cmd, callback func(wire), limit int) (*rpc, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cmd := manageCLI(command)
	reader, writer, e := os.Pipe()
	if e != nil {
		return nil, e
	}
	defer reader.Close()
	cmd.Stdin = reader
	r := &rpc{cmd: cmd, in: writer, writing: make(chan struct{}, 1), pending: map[string]chan wire{}, ended: make(chan struct{}), onEvent: callback, stderr: &boundedBuffer{}}
	cmd.Stderr = r.stderr
	out, e := cmd.StdoutPipe()
	if e != nil {
		writer.Close()
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		writer.Close()
		return nil, e
	}
	go func() {
		scan := bufio.NewScanner(out)
		scan.Buffer(make([]byte, 4096), limit)
		for scan.Scan() {
			var m wire
			if json.Unmarshal(scan.Bytes(), &m) != nil {
				continue
			}
			m.Raw = append(json.RawMessage{}, scan.Bytes()...)
			if m.Method == "" && len(m.ID) > 0 {
				r.mu.Lock()
				ch := r.pending[string(m.ID)]
				r.mu.Unlock()
				if ch != nil {
					select {
					case ch <- m:
					default: // A duplicate response must not stall other sessions.
					}
				}
			} else if callback != nil {
				callback(m)
			}
		}
		if err := scan.Err(); err != nil {
			// The transport is unusable for every session. The child may be
			// blocked writing the rest of the frame, so Wait alone can never
			// notify callers or allow the Host to replace this process.
			fmt.Fprintf(r.stderr, "RPC read failed: %v", err)
			_ = cmd.Kill()
		}
		_ = writer.Close()
		_ = cmd.Wait()
		close(r.ended)
	}()
	go func() {
		select {
		case <-ctx.Done():
			r.Close()
		case <-r.ended:
		}
	}()
	return r, nil
}
func (r *rpc) Send(v any) error {
	return r.send(context.Background(), v)
}

func (r *rpc) send(ctx context.Context, v any) error {
	// Serialize whole frames independently of the pending-response map.
	// A cancelled waiter must never submit its request later.
	select {
	case r.writing <- struct{}{}:
		defer func() { <-r.writing }()
	case <-ctx.Done():
		return ctx.Err()
	case <-r.ended:
		return fmt.Errorf("The engine exited: %s", r.stderr.String())
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Once a frame starts, give it time to finish even if just one caller
	// cancels. A timed-out pipe may contain partial JSON and cannot be reused.
	deadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	n, err := r.writeFrame(append(data, '\n'), deadline)
	if err != nil && (n > 0 || errors.Is(err, os.ErrDeadlineExceeded)) {
		fmt.Fprintf(r.stderr, "RPC write failed: %v", err)
		r.abortWrite()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return fmt.Errorf("RPC write failed: %w", context.DeadlineExceeded)
		}
	}
	return err
}

func (r *rpc) abortWrite() {
	if r.cmd != nil {
		_ = r.cmd.Kill()
	}
	_ = r.in.Close()
}

func (r *rpc) writeFrame(frame []byte, deadline time.Time) (int, error) {
	err := r.in.SetWriteDeadline(deadline)
	if err == nil {
		return r.in.Write(frame)
	}
	if !errors.Is(err, os.ErrNoDeadline) {
		return 0, err
	}
	return r.writeWithTimer(frame, deadline)
}

func (r *rpc) writeWithTimer(frame []byte, deadline time.Time) (int, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0, os.ErrDeadlineExceeded
	}
	finished := make(chan struct{})
	timer := time.AfterFunc(remaining, func() {
		r.abortWrite()
		close(finished)
	})
	written, err := r.in.Write(frame)
	if !timer.Stop() {
		<-finished
		return written, os.ErrDeadlineExceeded
	}
	return written, err
}

func (r *rpc) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return r.call(ctx, ctx, method, params, nil)
}

// A caller can stop a queued prompt while keeping the reply alive after
// submission to obtain the native identifiers needed for interruption.
func (r *rpc) call(sendCtx, replyCtx context.Context, method string, params any, sent func()) (json.RawMessage, error) {
	r.mu.Lock()
	r.next++
	id := fmt.Sprint(r.next)
	ch := make(chan wire, 1)
	r.pending[id] = ch
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.pending, id); r.mu.Unlock() }()
	if e := r.send(sendCtx, object{"jsonrpc": "2.0", "id": r.nextID(id), "method": method, "params": params}); e != nil {
		return nil, e
	}
	if sent != nil {
		sent()
	}
	select {
	case m := <-ch:
		if len(m.Error) > 0 {
			var rejection struct{ Code int }
			if json.Unmarshal(m.Error, &rejection) == nil {
				switch rejection.Code {
				case -32602:
					return nil, fmt.Errorf("%s: %w: %s", method, errRPCInvalidParams, m.Error)
				case -32000:
					return nil, rpcAuthRequiredError(fmt.Sprintf("%s: %s", method, m.Error))
				}
			}
			return nil, fmt.Errorf("%s: %s", method, string(m.Error))
		}
		return m.Result, nil
	case <-r.ended:
		return nil, fmt.Errorf("The engine exited: %s", r.stderr.String())
	case <-replyCtx.Done():
		return nil, replyCtx.Err()
	}
}
func (r *rpc) nextID(id string) json.RawMessage { return json.RawMessage(id) }
func (r *rpc) Reply(id json.RawMessage, result any) {
	_ = r.Send(object{"jsonrpc": "2.0", "id": id, "result": result})
}

// A host shutdown can cut off the final protocol acknowledgement. Only
// substitute cancellation after reaping the owned child and verifying that
// its whole process group is gone. Never close a shared host for one turn.
func (r *rpc) shutdownError(host context.Context, err error) error {
	if host.Err() == nil || !errors.Is(err, ErrExecutionUnknown) {
		return err
	}
	r.Close()
	if r.cmd.Exited() {
		return context.Canceled
	}
	return err
}

func (r *rpc) Close() {
	r.closeOnce.Do(func() {
		select {
		case <-r.ended:
			if r.cmd.Process != nil {
				_ = r.cmd.Kill()
			}
			return
		default:
		}
		if r.cmd.Process == nil {
			return
		}
		_ = r.in.Close()
		_ = r.cmd.Terminate()
		select {
		case <-r.ended:
		case <-time.After(1500 * time.Millisecond):
			_ = r.cmd.Kill()
			<-r.ended
		}
	})
}

func decode(raw json.RawMessage) object { v := object{}; _ = json.Unmarshal(raw, &v); return v }
func str(m object, k string) string     { v, _ := m[k].(string); return v }
func obj(m object, k string) object     { v, _ := m[k].(map[string]any); return v }
func array(m object, k string) []any    { v, _ := m[k].([]any); return v }
