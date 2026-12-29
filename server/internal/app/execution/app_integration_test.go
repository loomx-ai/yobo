//go:build integration

package execution

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"yobo/server/internal/app/dingtalkchannel/channeltest"

	"yobo/server/internal/engine"
	"yobo/server/internal/engine/enginetest"
)

func TestRealHarness(t *testing.T) {
	engine := os.Getenv("YOBO_TEST_ENGINE")
	if engine == "" {
		t.Skip("set YOBO_TEST_ENGINE to verify the native protocol and Yobo tools")
	}
	a := realApp(t, engine)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	called := false
	result, e := a.executeEngine(ctx, engineInput{Engine: engine, Model: os.Getenv("YOBO_TEST_" + strings.ToUpper(engine) + "_MODEL"), Instructions: "You are testing an integration. You must use the yobo_ping tool exactly once, then reply with its response. Do not use any other tools.", Prompt: "Call yobo_ping with value integration-check and return the result.", Tools: []ToolSpec{{Name: "yobo_ping", Description: "Integration test", Schema: schema(object{"value": field("value")}, "value")}}, Call: func(_ context.Context, name string, raw json.RawMessage) (string, error) {
		called = true
		if name != "yobo_ping" {
			t.Error(name)
		}
		return "YOBO_PROTOCOL_OK", nil
	}, Native: func(id string) {
		if id == "" {
			t.Error("empty native ID")
		}
	}})
	if e != nil {
		t.Fatal(e)
	}
	if !called || !strings.Contains(result, "YOBO_PROTOCOL_OK") {
		t.Fatalf("tool path did not complete: %q", result)
	}
	t.Log(engine, "real protocol/tool response verified")
}

func TestRealNativeNetworkTool(t *testing.T) {
	engine := os.Getenv("YOBO_TEST_ENGINE")
	if !supportedEngine(engine) {
		t.Skip("set YOBO_TEST_ENGINE to verify native shell and network tools")
	}
	a := realApp(t, engine)
	st, _ := a.store.Snapshot()
	want := "YOBO_NATIVE_NETWORK_" + ID()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(want)) }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	got, err := a.executeEngine(ctx, engineInput{
		Engine: engine, Model: os.Getenv("YOBO_TEST_" + strings.ToUpper(engine) + "_MODEL"), Directory: st.Settings.Workdir,
		Instructions: "Use your native shell tool to run the provided curl command. Return only the actual HTTP response body. Do not use web search or delegate. No Yobo tools are provided.",
		Prompt:       "Run: curl --noproxy '*' --fail --silent --max-time 10 " + server.URL,
		Approve: func(_ context.Context, name string, _ json.RawMessage) error {
			t.Log("native approval:", name)
			return nil
		},
	})
	if err != nil || !strings.Contains(got, want) {
		t.Fatal("native network tool failed", got, err)
	}
	t.Log(engine, "native shell fetched the test server response without Yobo tools")
}

func TestRealDingTalkCodexLocalTool(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "codex" {
		t.Skip("set YOBO_TEST_ENGINE=codex to test native tools in a DingTalk run")
	}
	paths := enginetest.RealPaths(t, "codex")
	a, s := newDingTalkTest(t)
	account, _, _ := s.Pair(t, "robot-a")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := a.runtimes.Detect(engine.Paths{CodexPath: paths["codex"]}).Wait(ctx); err != nil {
		t.Fatal(err)
	}
	h, err := engine.New(a.ctx, a.dataDir, a.runtimes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	a.engines = h
	message := channeltest.Message(account, "native-tool", false, "owner", "org", "Use your native shell tool to run cat local-tool-check.txt in the current directory. Reply with only its exact output. Do this directly, without creating work or calling other tools.")
	if err := s.Accept(ctx, account, message); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	r := st.Runs[0]
	want := "YOBO_LOCAL_TOOL_" + ID()
	if err := os.WriteFile(filepath.Join(r.Workdir, "local-tool-check.txt"), []byte(want+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r.Model = os.Getenv("YOBO_TEST_CODEX_MODEL")
	a.process(ctx, r)
	st, _ = a.store.Snapshot()
	if got := st.Run(r.ID); got.Status != "completed" || !strings.Contains(got.Result, want) {
		t.Fatalf("DingTalk run could not read the local file through Codex: status=%s result=%q error=%q", got.Status, got.Result, got.Error)
	}
}

func TestRealWorkflow(t *testing.T) {
	if os.Getenv("YOBO_TEST_WORKFLOW") != "1" {
		t.Skip("set YOBO_TEST_WORKFLOW=1 for cross-engine file workflow")
	}
	a := realApp(t, "codex", "deepseek")
	st, _ := a.store.Snapshot()
	c := Conversation{ID: ID(), BotID: st.Bots[0].ID, Workdir: st.Settings.Workdir, Created: now()}
	child := Bot{ID: ID(), Name: "Nomi", Role: testChinese["local organizer role"], Engine: "deepseek", Model: os.Getenv("YOBO_TEST_DEEPSEEK_MODEL"), Instructions: "Use only Yobo tools. Follow the exact requested filename and content; write the file then report it."}
	file := File{ID: ID(), ConversationID: c.ID, Name: "notes.txt", Kind: "attachment", Created: now()}
	source := filepath.Join(a.dataDir, "files", file.ID)
	os.WriteFile(source, []byte("Yobo is a personal desktop assistant. It has isolated Bot conversations, explicit approvals, and local files."), 0600)
	root := Run{ID: ID(), ConversationID: c.ID, BotID: c.BotID, TargetBotID: child.ID, RequestID: ID(), Status: "queued", Phase: "router", Engine: "codex", Model: os.Getenv("YOBO_TEST_CODEX_MODEL"), Workdir: c.Workdir, Files: []string{file.ID}, Created: now()}
	prompt := "@Nomi (bot ID " + child.ID + testChinese["delegate a Chinese summary"]
	root.Goal = prompt
	a.store.Update("test", "", "", func(st *State) error {
		st.Bots = append(st.Bots, child)
		st.Conversations = append(st.Conversations, c)
		st.Files = append(st.Files, StoredFile{File: file, LocalPath: source})
		st.Runs = append(st.Runs, root)
		st.Messages = append(st.Messages, Message{ID: ID(), ConversationID: c.ID, Role: "user", Text: prompt, RunID: root.ID, Files: root.Files})
		return nil
	})
	a.signal()
	deadline := time.Now().Add(3 * time.Minute)
	approved := false
	for time.Now().Before(deadline) {
		st, _ = a.store.Snapshot()
		for _, p := range st.Approvals {
			if p.Status == "pending" {
				args := decode(p.Arguments)
				if p.Tool != "write_file" || str(args, "path") != "brief.md" {
					a.Resolve(p.ID, p.Digest, "rejected")
					t.Fatal("unexpected operation", p.Tool)
				}
				if !approved {
					if _, e := os.Stat(filepath.Join(c.Workdir, "brief.md")); !os.IsNotExist(e) {
						t.Fatal("wrote before approval")
					}
					a.Resolve(p.ID, p.Digest, "deferred")
					time.Sleep(50 * time.Millisecond)
				}
				if e := a.Resolve(p.ID, p.Digest, "approved"); e != nil {
					t.Fatal(e)
				}
				approved = true
			}
		}
		v := st.Run(root.ID)
		childrenComplete := true
		childrenFound := false
		for _, child := range st.Runs {
			if child.ParentID == root.ID {
				childrenFound = true
				if !terminal(child.Status) {
					childrenComplete = false
				}
			}
		}
		if terminal(v.Status) && childrenFound && childrenComplete {
			if v.Status != "completed" {
				t.Fatal(v.Status, v.Error)
			}
			if v.Phase == "summary_failed" {
				t.Fatal(v.Error)
			}
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	st, _ = a.store.Snapshot()
	v := st.Run(root.ID)
	if v.Status != "completed" {
		a.Cancel(root.ID)
		t.Fatal("workflow timed out", v.Status)
	}
	if !approved {
		t.Fatal("no actual approved write")
	}
	b, e := os.ReadFile(filepath.Join(c.Workdir, "brief.md"))
	if e != nil || !strings.Contains(string(b), "# Yobo") {
		t.Fatal("real artifact missing", e)
	}
	found := false
	for _, r := range st.Runs {
		if r.ParentID == root.ID && r.Engine == "deepseek" && r.Status == "completed" {
			found = true
		}
	}
	if !found {
		t.Fatal("cross-engine worker did not finish")
	}
	t.Log("Codex Router → independent DeepSeek Worker → approved file → durable result verified")
}
