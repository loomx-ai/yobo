package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"
)

func toolServer(ctx context.Context, in Input) (string, string, func(), error) {
	token := token()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	var mu sync.Mutex
	var active sync.WaitGroup
	closed := false
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second}
	specs := map[string]bool{}
	for _, tool := range in.Tools {
		specs[tool.Name] = true
	}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.Method != "POST" {
			http.Error(w, "unauthorized", 401)
			return
		}
		mu.Lock()
		if closed || ctx.Err() != nil {
			mu.Unlock()
			http.Error(w, "session closed", http.StatusGone)
			return
		}
		active.Add(1)
		mu.Unlock()
		defer active.Done()
		var request wire
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		if len(request.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		p := decode(request.Params)
		var result any
		switch request.Method {
		case "initialize":
			result = object{"protocolVersion": "2025-03-26", "capabilities": object{"tools": object{}}, "serverInfo": object{"name": "yobo-local", "version": "0.1.0"}}
		case "tools/list":
			result = object{"tools": in.Tools}
		case "tools/call":
			name := str(p, "name")
			raw, _ := json.Marshal(p["arguments"])
			value := ""
			var err error
			if !specs[name] || in.Call == nil {
				err = errors.New("The tool is outside the authorized scope.")
			} else {
				value, err = in.Call(ctx, name, raw)
			}
			if err != nil {
				value = err.Error()
			}
			result = object{"content": []any{object{"type": "text", "text": value}}, "isError": err != nil}
		case "ping":
			result = object{}
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(object{"jsonrpc": "2.0", "id": request.ID, "error": object{"code": -32601, "message": "method not found"}})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(object{"jsonrpc": "2.0", "id": request.ID, "result": result})
	})
	go server.Serve(listener)
	return "http://" + listener.Addr().String() + "/mcp", token, func() {
		mu.Lock()
		closed = true
		mu.Unlock()
		cancel()
		_ = server.Close()
		active.Wait()
	}, nil
}

// ACP's baseline MCP transport is stdio. Reuse the session's scoped HTTP
// server so that both transports apply the same tool and cancellation checks.
func stdioToolServer(endpoint, key string) (object, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	return object{
		"name": "yobo", "command": exe, "args": []string{"--mcp-stdio"},
		"env": []object{
			{"name": "YOBO_MCP_PORT", "value": u.Port()},
			{"name": "YOBO_MCP_TOKEN", "value": key},
		},
	}, nil
}
