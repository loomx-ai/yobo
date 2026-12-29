package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

func (a *API) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return
	}
	after, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if after == 0 {
		after, _ = strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch, unsub := a.store.Subscribe()
	defer unsub()
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		events, e := a.store.Events(after)
		if e != nil {
			return
		}
		for _, event := range events {
			b, _ := json.Marshal(event)
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, e = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", event.Sequence, b); e != nil {
				return
			}
			after = event.Sequence
		}
		flusher.Flush()
		if len(events) == 200 {
			continue
		}
		select {
		case <-r.Context().Done():
			return
		case <-a.context.Done():
			return
		case <-ch:
		case <-tick.C:
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, e = fmt.Fprint(w, ": heartbeat\n\n"); e != nil {
				return
			}
			flusher.Flush()
		}
	}
}
