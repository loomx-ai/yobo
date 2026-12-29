package engine

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// PreviousCodexStopped checks the macOS desktop's old shared app-server.
// sharedCodex always launched it in the data directory. Older stores have no
// process identifiers, so require a successful scan with a positive control:
// the probe itself must be visible in the directory. Never signal a stale PID.
func PreviousCodexStopped(dir string) bool {
	if runtime.GOOS != "darwin" || dir == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-a", "-u", strconv.Itoa(os.Getuid()), "-d", "cwd", "-FpR", ".")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	probe, self := strconv.Itoa(cmd.Process.Pid), strconv.Itoa(os.Getpid())
	seen, pid := false, ""
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSpace(line)
		if id, ok := strings.CutPrefix(line, "p"); ok {
			if pid != "" {
				return false
			}
			pid = id
		}
		if parent, ok := strings.CutPrefix(line, "R"); ok {
			if pid == "" || pid != probe && pid != self && parent != probe {
				return false
			}
			seen = seen || pid == probe
			pid = ""
		}
	}
	return seen && pid == ""
}
