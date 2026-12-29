package enginetest

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/net/websocket"
)

// Emulate the application's HTTP/Remote mux protocol, independently of ACP.
func deepseekWebProcess() {
	if os.Getenv("YOBO_FAKE_WEB") != "1" {
		return
	}
	if _, err := os.Stat(os.Args[len(os.Args)-1] + ".ignore-term"); err == nil {
		signal.Ignore(syscall.SIGTERM)
	}
	logFile, err := os.Create(os.Args[len(os.Args)-1])
	if err != nil {
		os.Exit(2)
	}
	defer logFile.Close()
	var mu sync.Mutex
	log := json.NewEncoder(logFile)
	frames := make(chan object, 64)
	sid := "web-session"
	records := []any{}
	seq := 0
	running := false
	event := func(kind string, data object) {
		value := object{"type": kind, "seq": seq, "data": data}
		seq++
		record := object{"type": "event", "event": value}
		records = append(records, record)
		frames <- object{"type": "item", "streamId": "session", "value": record}
	}
	status := func(running bool) {
		frames <- object{"type": "item", "streamId": "events", "value": object{"type": "emit", "event": "api-session/status", "args": []any{sid, running}}}
	}
	finish := func(text string) {
		running = false
		// The application event stream can overtake its Session journal.
		status(false)
		message := object{"message": object{"content": []any{object{"type": "text", "text": text}}}}
		if text == "metered" {
			event("assistant/attempt", object{"stream": []any{
				object{"chunk": object{"type": "usage", "usage": object{"totalTokens": 5}}},
				object{"chunk": object{"type": "usage", "usage": object{"totalTokens": 15}}},
			}})
			message["usage"] = object{"inputTokens": 600, "cacheReadTokens": 300, "cacheWriteTokens": 100, "outputTokens": 250, "reasoningTokens": 80, "totalTokens": 1250}
		}
		event("assistant/message", message)
		event("turn/end", object{"reason": object{"kind": "completed"}})
	}
	mux := http.NewServeMux()
	mux.Handle("/api/remote.mux", websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		for range 2 {
			var open object
			if websocket.JSON.Receive(ws, &open) != nil {
				return
			}
			id := str(open, "streamId")
			value := object{"type": "snapshot"}
			if id == "events" {
				value = object{"type": "ready", "clientId": "fake-client"}
			}
			if websocket.JSON.Send(ws, object{"type": "item", "streamId": id, "value": value}) != nil {
				return
			}
		}
		for frame := range frames {
			if websocket.JSON.Send(ws, frame) != nil {
				return
			}
		}
	}))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.SetCookie(w, &http.Cookie{Name: "dsh-auth-test", Value: "fake-cookie"})
			w.WriteHeader(303)
			return
		}
		if r.Header.Get("Cookie") != "dsh-auth-test=fake-cookie" {
			w.WriteHeader(401)
			return
		}
		var envelope object
		if json.NewDecoder(r.Body).Decode(&envelope) != nil {
			w.WriteHeader(400)
			return
		}
		method := strings.TrimPrefix(r.URL.Path, "/api/")
		args := obj(obj(envelope, "payload"), "args")
		request := obj(args, "request")
		mu.Lock()
		defer mu.Unlock()
		log.Encode(object{"method": method, "params": args})
		value := object{}
		var failure object
		switch method {
		case "session/create":
			value["sessionId"] = sid
		case "session/selectModel":
			value["selected"] = object{"provider": request["provider"], "model": request["model"]}
		case "session/prompt":
			if _, err := os.Stat(os.Args[len(os.Args)-1] + ".reject"); err == nil && str(request, "mode") == "steer" {
				failure = object{"code": "session/agent-busy", "message": "rejected"}
				break
			}
			value["accepted"] = true
			text := str(array(request, "content")[0].(map[string]any), "text")
			if str(request, "mode") == "queue" {
				text = str(decode([]byte(text)), "prompt")
			}
			if !running {
				running = true
				status(true)
				event("turn/start", object{})
			}
			event("user/message", object{"source": object{"kind": "user", "rpcId": request["requestId"]}})
			if text == "steer-hold" {
				frames <- object{"type": "item", "streamId": "session", "value": object{"type": "assistant-stream", "frame": object{"chunk": object{"type": "text-delta", "text": "waiting"}}}}
			} else if text == "permission" {
				frames <- object{"type": "item", "streamId": "events", "value": object{"type": "waterfall", "event": "approval/request", "eventId": "permission", "agentId": sid, "request": object{"toolName": "Bash"}}}
			} else {
				finish(text)
			}
		case "session/events", "session/page":
			if (method == "session/events") != (os.Getenv("YOBO_FAKE_DSH_EVENTS") == "1") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			cut, _ := request["throughSeq"].(float64)
			page := []any{}
			for _, record := range records {
				if float64(obj(record.(object), "event")["seq"].(int)) <= cut {
					page = append(page, record)
				}
			}
			value["records"] = page
		case "session/cancel":
			status(false)
		case "$events/result":
			finish(str(obj(args, "outcome"), "value"))
		default:
			w.WriteHeader(404)
			return
		}
		result := object{"ok": true, "value": value}
		if failure != nil {
			result = object{"ok": false, "error": failure}
		}
		_ = json.NewEncoder(w).Encode(object{"type": "server-response", "rpcId": envelope["rpcId"], "result": result})
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(3)
	}
	fmt.Printf("dsh web: http://%s/?token=fake-token\n", listener.Addr())
	_ = http.Serve(listener, mux)
	os.Exit(0)
}
