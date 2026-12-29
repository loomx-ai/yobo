package execution

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/engine/enginetest"
)

func TestEngineProcess(t *testing.T) { enginetest.Run() }

func TestExternalACPChat(t *testing.T) {
	for name := range fixtureACPPaths(filepath.Join(t.TempDir(), "not-installed")) {
		t.Run(name, func(t *testing.T) {
			fixture := enginetest.New(t, name)
			var conversation string
			app := configuredTestApp(t, func(st *State) {
				st.Settings.ACPPaths[name] = fixture.Path
				st.Settings.DefaultEngine, st.Bots[0].Engine = name, name
				conversation = st.MainConversation(st.Bots[0].ID).ID
			})
			ctx, cancel := context.WithTimeout(t.Context(), runtimeFixtureTimeout)
			defer cancel()
			if err := app.runtimes.LatestDetection().Wait(ctx); err != nil {
				t.Fatal(err)
			}
			run, err := app.SendMessage(conversation, chat.SendMessageInput{RequestID: ID(), Text: "Reply with CHAT-" + name})
			if err != nil {
				t.Fatal(err)
			}
			for {
				state, _ := app.store.Snapshot()
				current := state.Run(run.ID)
				if current != nil && terminal(current.Status) {
					want := "CHAT-" + name
					if current.Engine != name || current.Status != "completed" || current.Result != want || len(current.NativeIDs) != 1 {
						t.Fatalf("unexpected native chat result: %+v", current)
					}
					var replies []string
					for _, message := range state.Messages {
						if message.RunID == run.ID && message.ConversationID == conversation && message.Role == "assistant" {
							replies = append(replies, message.Text)
						}
					}
					if len(replies) != 1 || replies[0] != want {
						t.Fatalf("stored replies: %q, want a single %q", replies, want)
					}
					return
				}
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(10 * time.Millisecond):
				}
			}
		})
	}
}

// Business tests use the same public runtime and execution interface as App.
// Every unavailable runtime has an explicit missing path, so fixture setup
// cannot discover user credentials or automatically download another engine.
func fakeEngineApp(t *testing.T, name string) (*Service, RuntimeInfo, string) {
	t.Helper()
	f := enginetest.New(t, name)
	missing := filepath.Join(f.Dir, "not-installed")
	paths := engine.Paths{CodexPath: missing, DeepSeekPath: missing, QoderPath: missing, AntigravityPath: missing, OpencodePath: missing}
	paths.ACPPaths = fixtureACPPaths(missing)
	switch name {
	case "codex":
		paths.CodexPath = f.Path
	case "deepseek":
		paths.DeepSeekPath = f.Path
	case "qoder":
		paths.QoderPath = f.Path
	case "opencode":
		paths.OpencodePath = f.Path
	}
	m := newRuntimes(f.Dir)
	t.Cleanup(m.Close)
	m.SetKey("test-key")
	if err := m.Detect(paths).Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	info, err := m.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h, err := engine.New(ctx, f.Dir, m)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	a := &Service{ctx: ctx, dataDir: f.Dir, runtimes: m, engines: h}
	t.Cleanup(func() { cancel(); h.Close() })
	return a, info, f.Log
}

func fakeCodexApp(t *testing.T) (*Service, RuntimeInfo, string) {
	t.Helper()
	return fakeEngineApp(t, "codex")
}

func fakeACPApp(t *testing.T, name string) (*Service, RuntimeInfo, string) {
	t.Helper()
	return fakeEngineApp(t, name)
}

func codexTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}
