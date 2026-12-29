//go:build integration

package engine

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// The native API is experimental. This pins the operations and the fields the
// adapter depends on to a real server. Opt in with YOBO_TEST_ENGINE=opencode
// and TEST_RUN='^TestRealOpencodeContract$'. It spends no model requests.
func TestRealOpencodeContract(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "opencode" {
		t.Skip("set YOBO_TEST_ENGINE=opencode to check the V2 API contract")
	}
	a := realHost(t)
	info, err := a.runtimes.Get("opencode")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("OpenCode %s, verified against %s", info.Version, opencodeVerified)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p, err := a.startOpencode(ctx, info, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.stop()
	status, doc, err := p.client.do(ctx, "GET", "/openapi.json", nil)
	if err != nil || status != 200 {
		t.Fatalf("/openapi.json returned HTTP %d: %v", status, err)
	}
	paths := obj(doc, "paths")
	schemas := obj(obj(doc, "components"), "schemas")
	operation := func(method, path string) object { return obj(obj(paths, path), strings.ToLower(method)) }
	request := func(method, path string) object {
		return obj(obj(obj(obj(operation(method, path), "requestBody"), "content"), "application/json"), "schema")
	}
	need := func(schema object, label string, keys ...string) {
		t.Helper()
		properties := obj(schema, "properties")
		for _, key := range keys {
			if properties[key] == nil {
				t.Errorf("%s no longer offers %q", label, key)
			}
		}
	}
	for _, route := range opencodeRoutes {
		method, path, _ := strings.Cut(route, " ")
		if len(operation(method, path)) == 0 {
			t.Errorf("missing operation %s", route)
		}
	}
	need(request("POST", "/api/session"), "session creation", "title", "location", "agent", "model", "permissions", "metadata")
	need(request("POST", "/api/session/{sessionID}/prompt"), "prompt", "text", "files", "delivery")
	need(request("POST", "/api/session/{sessionID}/model"), "in-session model selection", "model")
	need(request("PUT", "/api/experimental/mcp/{server}"), "MCP registration", "config")
	need(request("POST", "/api/session/{sessionID}/permission/{requestID}/reply"), "permission reply", "decision")
	remote := obj(schemas, "Mcp.RemoteConfigEncoded")
	need(remote, "remote MCP configuration", "type", "url", "headers", "codemode", "timeout")
	need(obj(obj(remote, "properties"), "timeout"), "MCP timeouts", "execution")
	need(obj(schemas, "PromptInput.FileAttachment"), "file attachment", "uri")
	need(obj(schemas, "Model.Ref"), "model reference", "providerID", "id")
	need(obj(schemas, "Session.Info"), "session", "outcome", "title", "metadata", "tokens")
	need(obj(schemas, "TokenUsage.Info"), "token usage", "input", "output", "reasoning", "cache")
	need(obj(schemas, "Session.Message.Assistant"), "assistant message", "content", "error")
	need(obj(schemas, "Session.StructuredError"), "execution error", "message")
	need(obj(schemas, "Permission.Request"), "permission request", "id", "sessionID", "action", "resources")
	if delivery := array(obj(schemas, "Session.Inbox.Delivery"), "enum"); len(delivery) == 0 || delivery[0] != "steer" {
		t.Errorf("steer delivery is no longer the first inbox delivery mode: %v", delivery)
	}
}
