//go:build integration

package engine

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestRealCodexMultipleLoadedThreads(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "codex" {
		t.Skip("set YOBO_TEST_ENGINE=codex for a real app-server protocol check")
	}
	a := realHost(t)
	info, err := a.runtimes.Get("codex")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	s, err := a.sharedCodex(ctx, info)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for i := 0; i < 2; i++ {
		params := object{"cwd": a.dataDir, "ephemeral": true}
		if model := os.Getenv("YOBO_TEST_CODEX_MODEL"); model != "" {
			params["model"] = model
		}
		raw, err := s.client.Call(ctx, "thread/start", params)
		if err != nil {
			t.Fatal(err)
		}
		id := str(obj(decode(raw), "thread"), "id")
		if id == "" || ids[id] {
			t.Fatal("thread identity not independent", id)
		}
		ids[id] = true
	}
	raw, err := s.client.Call(ctx, "thread/loaded/list", object{})
	if err != nil {
		t.Fatal(err)
	}
	loaded := map[string]bool{}
	for _, id := range array(decode(raw), "data") {
		loaded[id.(string)] = true
	}
	for id := range ids {
		if !loaded[id] {
			t.Fatal("thread missing from shared process", id)
		}
		if _, err := s.client.Call(ctx, "thread/unsubscribe", object{"threadId": id}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Models(ctx, "codex"); err != nil {
		t.Fatal(err)
	}
	if a.codexServer != s {
		t.Fatal("model catalog started another process")
	}
	t.Log("two independent threads and model/list verified on one real app-server")
}
