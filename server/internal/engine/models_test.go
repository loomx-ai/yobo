package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestModelSelectionValidatesLoadedCatalogWithoutNativeCalls(t *testing.T) {
	for _, choice := range []struct{ engine, model, effort, tier string }{
		{"codex", "test-model", "low", "priority"},
		{"qoder", "model-one", "none", ""},
		{"deepseek", "deepseek-v4-pro", "", ""},
		{"antigravity", "model-one", "low", ""},
	} {
		t.Run(choice.engine, func(t *testing.T) {
			h, _, log := fakeHost(t, choice.engine)
			if _, err := h.Models(codexTestContext(t), choice.engine); err != nil {
				t.Fatal(err)
			}
			readLog := func() []byte {
				t.Helper()
				body, err := os.ReadFile(log)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				return body
			}
			before := readLog()
			if err := h.ValidateModelSelection(choice.engine, choice.model, choice.effort, choice.tier); err != nil {
				t.Fatalf("known selection was rejected: %v", err)
			}
			if err := h.ValidateModelSelection(choice.engine, "missing-model", "", ""); !errors.Is(err, ErrModelUnavailable) {
				t.Fatalf("unknown model in loaded catalog: %v", err)
			}
			if !bytes.Equal(before, readLog()) {
				t.Fatal("validating saved configuration called a native Agent")
			}
		})
	}
}

func TestCodexModelCatalog(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		lastPage     string
		repeated     bool
		want         []ModelOption
	}{
		{name: "pages", config: `{}`, want: []ModelOption{{ID: "one", Label: "Model One", IsDefault: true}, {ID: "two", Label: "two"}}},
		{name: "repeated cursor", config: `{}`, repeated: true},
		{name: "Magpie alias across pages", config: `{}`,
			lastPage: `{"data":[{"id":"codex/hidden","displayName":"Hidden Model","supportedReasoningEfforts":[{"reasoningEffort":"high","description":"Thorough"}]}]}`,
			want:     []ModelOption{{ID: "one", Label: "Model One", IsDefault: true}, {ID: "codex/hidden", AliasID: "hidden", Label: "Hidden Model", ReasoningEfforts: []ReasoningOption{{Effort: "high", Description: "Thorough"}}}}},
		{name: "same name with incompatible capabilities", config: `{}`,
			lastPage: `{"data":[{"id":"codex/hidden","displayName":"Hidden Model"}]}`,
			want:     []ModelOption{{ID: "one", Label: "Model One", IsDefault: true}, {ID: "codex/hidden", Label: "Hidden Model"}}},
		{name: "configured model absent from catalog", config: `{"model":"gpt-6.1-sol"}`, want: []ModelOption{{ID: "gpt-6.1-sol", Label: "gpt-6.1-sol", IsDefault: true}, {ID: "one", Label: "Model One"}, {ID: "two", Label: "two"}}},
		{name: "configured model on later page", config: `{"model":"two"}`, want: []ModelOption{{ID: "one", Label: "Model One"}, {ID: "two", Label: "two", IsDefault: true}}},
		{name: "configured hidden model", config: `{"model":"hidden"}`, want: []ModelOption{{ID: "one", Label: "Model One"}, {ID: "hidden", Label: "Hidden Model", IsDefault: true, ReasoningEfforts: []ReasoningOption{{Effort: "high", Description: "Thorough"}}}, {ID: "two", Label: "two"}}},
		{name: "profile overrides configured model", config: `{"model":"one","profile":"work","profiles":{"work":{"model":"gpt-6.1-sol"}}}`, want: []ModelOption{{ID: "gpt-6.1-sol", Label: "gpt-6.1-sol", IsDefault: true}, {ID: "one", Label: "Model One"}, {ID: "two", Label: "two"}}},
		{name: "profile inherits configured model", config: `{"model":"two","profile":"work","profiles":{"work":{}}}`, want: []ModelOption{{ID: "one", Label: "Model One"}, {ID: "two", Label: "two", IsDefault: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "codex")
			last := `{"data":[{"id":"two"},{"id":"one"}],"nextCursor":null}`
			if tc.lastPage != "" {
				last = tc.lastPage
			}
			if tc.repeated {
				last = `{"data":[],"nextCursor":"next"}`
			}
			script := `#!/bin/sh
reply() { printf '{"id":%s,"result":%s}\n' "$id" "$1"; }
while IFS= read -r line; do
id=$(printf '%s' "$line" | sed -E 's/.*"id":([0-9]+).*/\1/')
case "$line" in
  *'"method":"initialize"'*) reply '{}';;
  *'"method":"config/read"'*) reply '{"config":` + tc.config + `}';;
  *'"method":"model/list"'*)
    case "$line" in
      *'"cursor":null'*) reply '{"data":[{"id":"one","displayName":"Model One","isDefault":true},{"id":"hidden","displayName":"Hidden Model","hidden":true,"supportedReasoningEfforts":[{"reasoningEffort":"high","description":"Thorough"}]},{"id":""}],"nextCursor":"next"}';;
      *) reply '` + last + `';;
    esac;;
  *'"method":"initialized"'*) ;;
  *) exit 2;;
esac
done
`
			if err := os.WriteFile(path, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			m := NewRuntimes(dir)
			m.entries["codex"] = RuntimeInfo{Status: "ready", Path: path}
			a, err := New(context.Background(), dir, m)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.Close)
			got, err := a.Models(context.Background(), "codex")
			if tc.repeated {
				if err == nil {
					t.Fatal("repeated pagination must fail")
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("unexpected models: %+v, %v", got, err)
			}
			if len(got) > 1 && got[1].AliasID != "" {
				if err := a.ValidateModelSelection("codex", "hidden", "high", ""); err != nil {
					t.Fatal(err)
				}
				if resolved := m.resolveSelection("codex", ModelSelection{Model: "hidden"}); resolved.Model != "hidden" {
					t.Fatalf("changed the saved route: %+v", resolved)
				}
			}
		})
	}
}

func TestModelCatalogRequiresReadyRuntime(t *testing.T) {
	m := NewRuntimes(t.TempDir())
	a, err := New(context.Background(), t.TempDir(), m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	for _, engine := range []string{"unknown", "codex", "deepseek"} {
		if _, err := a.Models(context.Background(), engine); err == nil {
			t.Fatalf("unavailable engine %s returned models", engine)
		}
	}
	m.entries["deepseek"] = RuntimeInfo{Status: "ready"}
	if options, err := a.Models(context.Background(), "deepseek"); err != nil || len(options) == 0 {
		t.Fatal("Harness model IDs missing", options, err)
	}
}
