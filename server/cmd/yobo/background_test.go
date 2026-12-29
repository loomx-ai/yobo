package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"yobo/server/internal/devicesync"
)

func TestCheckBackgroundHostUsesLocalCredentialsAndDoesNotOpenStore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Harness fixtures require executable shell scripts")
	}
	dir := t.TempDir()
	program := func(name, auth string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo fixture-version; exit 0; fi\n" + auth + "\n"
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("DSH_HOME", filepath.Join(dir, "no-native-profile"))
	missing := filepath.Join(dir, "missing")
	plan := devicesync.BackgroundPlan{
		EnvironmentID: "environment",
		Harnesses: []devicesync.BackgroundHarness{
			{Name: "codex", Program: program("codex", "exit 1"), ForegroundAuthenticated: true},
			{Name: "deepseek", Program: program("dsh", "exit 1")},
			{Name: "qoder", Program: program("qoder", `echo '{"logged_in":true}'`)},
		},
		Directories: []string{dir, missing},
	}
	input, output := filepath.Join(dir, "plan.json"), filepath.Join(dir, "result.json")
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "untouched-store")
	if err := checkBackgroundHost(data, input, output); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	want := devicesync.BackgroundReport{EnvironmentID: "environment", Harnesses: map[string]string{"codex": "needs_unlock", "deepseek": "sign_in_required"}, Directories: []string{missing}}
	var report devicesync.BackgroundReport
	if err := json.Unmarshal(got, &report); err != nil || !reflect.DeepEqual(report, want) {
		t.Fatalf("background report = %+v, err = %v, want %+v", report, err, want)
	}
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("probe accessed the Yobo store: %v", err)
	}
	info, err := os.Stat(output)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("report must be private: %v %v", info, err)
	}
}
