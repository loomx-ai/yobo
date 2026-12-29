//go:build integration

package execution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/engine/enginetest"
)

// Seed explicit executable paths before New starts discovery. Real acceptance
// must reuse an installation, never download one as a fixture side effect.
func realApp(t *testing.T, selected ...string) *Service {
	t.Helper()
	paths := enginetest.RealPaths(t, selected...)
	dir := t.TempDir()
	workdir := filepath.Join(dir, "work")
	s, err := OpenStore(dir, workdir)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Update("test.configured", "", "", func(st *State) error {
		st.Settings.CodexPath, st.Settings.DeepSeekPath, st.Settings.QoderPath = paths["codex"], paths["deepseek"], paths["qoder"]
		st.Settings.AntigravityPath = paths["antigravity"]
		st.Settings.OpencodePath = paths["opencode"]
		st.Settings.DefaultEngine = selected[0]
		st.Bots[0].Engine = selected[0]
		return nil
	})
	closeErr := s.Close()
	if err != nil {
		t.Fatal(err)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	a, closeApp, err := OpenTestApp(dir, workdir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeApp)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := a.runtimes.LatestDetection().Wait(ctx); err != nil {
		t.Fatal(err)
	}
	for _, name := range selected {
		info, err := a.runtimes.Get(name)
		t.Logf("runtime=%s version=%s authenticated=%t", name, info.Version, info.Authenticated)
		if err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func TestRealModelCatalog(t *testing.T) {
	name := os.Getenv("YOBO_TEST_ENGINE")
	if name == "" {
		t.Skip("set YOBO_TEST_ENGINE to inspect an installed runtime's native catalog")
	}
	a := realApp(t, name)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	models, err := a.Models(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range models {
		t.Logf("model=%s default=%t", model.ID, model.IsDefault)
	}
}

func TestRealAntigravityChat(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "antigravity" {
		t.Skip("set YOBO_TEST_ENGINE=antigravity to test Bot chat with the installed CLI")
	}
	a := realApp(t, "antigravity")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	bot, err := a.BotCommands().SaveBot(ctx, bots.Bot{Name: "Antigravity acceptance", Engine: "antigravity"})
	if err != nil {
		t.Fatal(err)
	}
	models, err := a.Models(ctx, bot.Engine)
	if err != nil || len(models) == 0 {
		t.Fatalf("load Antigravity models: %v", err)
	}
	requested := os.Getenv("YOBO_TEST_ANTIGRAVITY_MODEL")
	var model, effort string
	for _, option := range models {
		if option.MatchesID(requested) || (requested == "" && option.IsDefault) {
			model, effort = option.ID, option.LegacyEffort(requested)
			if effort == "" && len(option.ReasoningEfforts) > 0 {
				effort = option.ReasoningEfforts[0].Effort
			}
			break
		}
	}
	if model == "" {
		t.Fatalf("Antigravity did not advertise the requested model %q", requested)
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		st, _ := a.store.Snapshot()
		busy := false
		for _, run := range st.Runs {
			if run.BotID == bot.ID && !terminal(run.Status) {
				busy = true
				break
			}
		}
		if !busy {
			break
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("waiting for Bot's introduction: %v", ctx.Err())
		}
	}
	if _, err := a.BotCommands().SetBotModel(ctx, bot.ID, bots.SetModelInput{
		Engine: bot.Engine, ExpectedEngine: bot.Engine, Model: model, ReasoningEffort: &effort,
	}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	conversation := st.MainConversation(bot.ID)
	marker := "YOBO-AGY-" + ID()
	send := func(prompt string) {
		t.Helper()
		run, err := a.SendMessage(conversation.ID, chat.SendMessageInput{RequestID: ID(), Text: prompt})
		if err != nil {
			t.Fatal(err)
		}
		for {
			st, _ := a.store.Snapshot()
			if r := st.Run(run.ID); r != nil && terminal(r.Status) {
				if r.Status != "completed" || !strings.Contains(r.Result, marker) || r.Model != model || r.ReasoningEffort != effort {
					t.Fatalf("Antigravity chat failed: status=%s result=%q error=%q", r.Status, r.Result, r.Error)
				}
				return
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	send("Reply with this exact code and no other text or tools: " + marker)
	send("Repeat the exact code from my previous message. Use no tools.")
	t.Logf("Antigravity Bot used model=%s thinking=%s and carried chat history into the next turn", model, effort)
}
