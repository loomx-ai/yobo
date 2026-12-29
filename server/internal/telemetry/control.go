package telemetry

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var projectToken, officialVersion, channel string
var fresh atomic.Bool
var current atomic.Pointer[lease]
var dropped atomic.Uint64
var generation atomic.Uint64

func Epoch() uint64 {
	active := current.Load()
	if !active.live() {
		return 0
	}
	return active.generation
}

func NewProfile() { fresh.Store(true) }
func Existing()   { fresh.Store(false) }
func disabled() bool {
	for _, key := range []string{"DO_NOT_TRACK", "YOBO_TELEMETRY_DISABLED", "CI"} {
		if in("1 true", strings.ToLower(os.Getenv(key))) {
			return true
		}
	}
	return false
}

type observation struct {
	at    time.Time
	apply func(*ledger)
}
type lease struct {
	generation uint64
	owner      string
	until      atomic.Int64
	input      chan observation
	preview    chan chan []byte
	done       chan struct{}
	cancel     context.CancelFunc
}

func (active *lease) live() bool {
	return active != nil && active == current.Load() && time.Now().UnixMilli() < active.until.Load()
}
func Enabled() bool { return current.Load().live() }
func (active *lease) record(apply func(*ledger)) {
	if !active.live() {
		return
	}
	select {
	case active.input <- observation{time.Now().UTC(), apply}:
	default:
		dropped.Add(1)
	}
}

type control struct {
	sync.Mutex
	ready       func()
	dir, secret string
	active      *lease
}

func (gate *control) allowed() bool {
	raw, err := os.ReadFile(filepath.Join(gate.dir, "choice"))
	return err == nil && string(raw) == "on" && !disabled()
}
func (gate *control) stop() {
	if active := gate.active; active != nil {
		current.CompareAndSwap(active, nil)
		active.cancel()
		<-active.done
		gate.active = nil
	}
}
func Attach(handler http.Handler, dir, secret string, connection map[string]any, ready func()) (http.Handler, func()) {
	if channel != "stable" || !release.MatchString(officialVersion) || !regexp.MustCompile(`^phc_[A-Za-z0-9_-]{20,128}$`).MatchString(projectToken) {
		return handler, func() {}
	}
	gate := &control{dir: filepath.Join(dir, "telemetry"), secret: secret, ready: ready}
	connection["statistics"] = map[string]string{"secret": secret, "dir": gate.dir, "version": officialVersion}
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/local/statistics" {
			handler.ServeHTTP(writer, request)
			return
		}
		if request.Method != "POST" || request.Header.Get("Origin") != "" || subtle.ConstantTimeCompare([]byte(request.Header.Get("Authorization")), []byte(secret)) != 1 {
			writer.WriteHeader(403)
			return
		}
		gate.serve(writer, request)
	}), func() { gate.Lock(); defer gate.Unlock(); gate.stop() }
}

type command struct {
	Op, Owner, Version, Source, Kind, Value, Locale, Host string
	Amount                                                int64
}

func (gate *control) serve(writer http.ResponseWriter, request *http.Request) {
	var cmd command
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cmd) != nil || cmd.Version != officialVersion || !validID(cmd.Owner, 4) {
		writer.WriteHeader(400)
		return
	}
	gate.Lock()
	defer gate.Unlock()
	path := filepath.Join(gate.dir, "telemetry.sqlite")
	if cmd.Op == "off" {
		Existing()
		gate.stop()
		dropped.Store(0)
		for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
			if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
				writer.WriteHeader(503)
				return
			}
		}
		return
	}
	if gate.active != nil && !gate.active.live() {
		gate.stop()
	}
	if cmd.Op == "suspend" || !gate.allowed() {
		gate.stop()
		if cmd.Op != "pause" && cmd.Op != "suspend" {
			writer.WriteHeader(403)
		}
		return
	}
	if gate.active != nil && gate.active.owner != cmd.Owner {
		writer.WriteHeader(409)
		return
	}
	if cmd.Op == "pause" {
		gate.stop()
		return
	}
	if cmd.Op == "renew" {
		until := time.Now().Add(90 * time.Second).UnixMilli()
		if gate.active != nil {
			gate.active.until.Store(until)
			return
		}
		source := "default_upgrade"
		if cmd.Source == "explicit" {
			source = "explicit"
		} else if fresh.Load() && cmd.Host == "child" {
			source = "default_new"
		}
		db, book, err := open(path, time.Now().UTC(), officialVersion, source)
		if err != nil {
			writer.WriteHeader(503)
			return
		}
		Existing()
		ctx, cancel := context.WithCancel(context.Background())
		active := &lease{owner: cmd.Owner, input: make(chan observation, 256), preview: make(chan chan []byte), done: make(chan struct{}), cancel: cancel}
		active.generation = generation.Add(1)
		active.until.Store(until)
		gate.active = active
		current.Store(active)
		if gate.ready != nil {
			gate.ready()
		}
		go func() {
			defer close(active.done)
			defer db.Close()
			defer current.CompareAndSwap(active, nil)
			defer cancel()
			book.run(ctx, active, gate.allowed, func() error { return book.save(db) })
		}()
		return
	}
	active := gate.active
	if !active.live() {
		writer.WriteHeader(409)
		return
	}
	switch cmd.Op {
	case "preview":
		reply := make(chan []byte, 1)
		select {
		case active.preview <- reply:
		case <-active.done:
			return
		case <-request.Context().Done():
			return
		}
		select {
		case raw := <-reply:
			writer.Write(raw)
		case <-active.done:
		case <-request.Context().Done():
		}
	case "ui":
		active.record(func(book *ledger) { book.ui(cmd) })
	default:
		writer.WriteHeader(400)
	}
}
func (book *ledger) run(ctx context.Context, active *lease, allowed func() bool, save func() error) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var sending batch
	answers := make(chan receipt, 1)
	dirty := false
	var nextCheck time.Time
	for {
		select {
		case <-ctx.Done():
			if dirty {
				save()
			}
			return
		case item := <-active.input:
			if active.live() {
				book.now = item.at
				item.apply(book)
				nextCheck = time.Time{}
				dirty = true
			}
		case reply := <-active.preview:
			book.now = time.Now().UTC()
			events := []event{}
			for _, key := range book.clean() {
				events = append(events, book.Queue[key].Event)
			}
			raw, _ := json.Marshal(fields{"distinct_id": book.ID, "pending": events, "expired": book.Expired, "retries": book.Retries, "rejected": book.Rejected, "warnings": book.Warnings, "dropped": dropped.Load()})
			reply <- raw
		case answer := <-answers:
			book.now = time.Now().UTC()
			book.ack(sending, answer)
			sending = batch{}
			nextCheck = time.Time{}
			dirty = true
		case now := <-ticker.C:
			if !active.live() || !allowed() {
				if dirty {
					save()
				}
				return
			}
			book.now = now.UTC()
			if book.expireLinks() {
				dirty = true
				nextCheck = time.Time{}
			}
			if len(sending.keys) == 0 && len(book.Queue) > 0 && !book.now.Before(nextCheck) {
				previous := len(book.Queue)
				sending = book.prepare()
				if len(sending.keys) == 0 {
					nextCheck = book.now.Add(time.Minute)
					for _, item := range book.Queue {
						nextCheck = minTime(nextCheck, minTime(item.Due, item.At.Add(dayLength)))
					}
				}
				dirty = dirty || previous != len(book.Queue) || len(sending.keys) > 0
				if len(sending.keys) > 0 {
					if save() != nil {
						return
					}
					dirty = false
					go func(out batch) {
						if active.live() && allowed() {
							answers <- send(ctx, endpoint, projectToken, officialVersion, out)
						} else {
							answers <- receipt{}
						}
					}(sending)
				}
			}
		}
		if dirty && len(active.input) == 0 {
			book.clean()
			if save() != nil {
				return
			}
			dirty = false
		}
	}
}
