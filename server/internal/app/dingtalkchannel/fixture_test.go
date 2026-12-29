package dingtalkchannel_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"yobo/server/internal/app"
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/app/execution"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/engine"
	"yobo/server/internal/secrets"
	"yobo/server/internal/state"
)

type channelServer struct {
	Store    *state.Store
	dataDir  string
	runtimes *engine.RuntimeManager
	ctx      context.Context
	dingtalk *dingtalkchannel.Service
}

func (a *channelServer) connect(vault *secrets.Vault, client *dingtalk.Client) *dingtalkchannel.Service {
	runs := execution.New(a.ctx, a.dataDir, a.Store, a.runtimes, nil, eventtasks.Sources{})
	_, channel := runs.Connect(vault, client)
	a.dingtalk = channel
	return channel
}
func newDingTalkTest(t *testing.T) (*channelServer, *channeltest.Fixture) {
	t.Helper()
	dir := t.TempDir()
	store, err := app.OpenStore(dir, filepath.Join(dir, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	a := &channelServer{Store: store, dataDir: dir, ctx: t.Context(), runtimes: engine.NewRuntimes(dir)}
	t.Cleanup(a.runtimes.Close)
	return a, channeltest.New(t, store, a.connect)
}

func reopen(t *testing.T, a *channelServer, s *channeltest.Fixture) {
	t.Helper()
	s.Close()
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := app.OpenStore(a.dataDir, filepath.Join(a.dataDir, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	a.Store, s.Store = st, st
	s.Service = a.connect(s.Vault, s.Client)
	t.Cleanup(s.Close)
}

func deliverPart(t *testing.T, s *channeltest.Fixture, p dingtalk.Receipt, text string, d dingtalk.Delivery) string {
	t.Helper()
	id := state.ID()
	if err := s.Store.Update("test.delivery", p.Conversation, p.Run, func(st *state.State) error {
		dingtalk.QueueDelivery(&st.DingTalkOutbox, p.ID, id, text, d)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.Deliver()
	st, _ := s.Store.Snapshot()
	for _, entry := range st.DingTalkOutbox {
		if entry.ID == p.ID+":"+id {
			return entry.State
		}
	}
	t.Fatal("delivery disappeared")
	return ""
}

func ackDingTalkTestFrame(s *channeltest.Fixture, a dingtalk.Account, frame dingtalk.Frame) (map[string]any, bool) {
	return dingtalk.Acknowledge(s.Context, frame, func(ctx context.Context, msg dingtalk.Message) error {
		return s.Accept(ctx, a, msg)
	})
}

func testSQLite(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "yobo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type object = map[string]any

func hash(v string) string          { return fmt.Sprintf("%x", sha256.Sum256([]byte(v))) }
func str(m object, k string) string { v, _ := m[k].(string); return v }
func obj(m object, k string) object { v, _ := m[k].(map[string]any); return v }

func marshal(v any) string { b, _ := json.Marshal(v); return string(b) }
func array(m object, key string) []any {
	values, _ := m[key].([]any)
	return values
}
