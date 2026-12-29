package execution

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsCommandShell(t *testing.T) {
	dir := t.TempDir()
	service := &Service{runtimes: newRuntimes(t.TempDir())}
	defer service.runtimes.Close()
	t.Setenv("SHELL", filepath.Join(dir, "missing-shell"))
	t.Setenv("YOBO_COMMAND_ENV", "inherited")
	command := `echo %YOBO_COMMAND_ENV%>"output & spaces.txt" && type "output & spaces.txt"`
	output, err := service.command(t.Context(), dir, command)
	if err != nil || strings.TrimSpace(output) != "inherited" {
		t.Fatalf("quoted shell command: %q, %v", output, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "output & spaces.txt")); err != nil || strings.TrimSpace(string(data)) != "inherited" {
		t.Fatalf("working directory: %q, %v", data, err)
	}
	if _, err := service.command(t.Context(), dir, `echo bad 1>&2 & exit /b 7`); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("missing command failure output: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err = service.command(ctx, dir, `"%SystemRoot%\System32\ping.exe" -n 30 127.0.0.1 >nul & echo late>cancelled.txt`)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shell cancellation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cancelled.txt")); !os.IsNotExist(err) {
		t.Fatal("cancelled shell continued executing")
	}
}
