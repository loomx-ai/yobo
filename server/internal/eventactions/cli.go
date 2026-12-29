package eventactions

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const (
	responseLimit = 1 << 20
	diffLimit     = 256 << 10
)

type Backend interface {
	ReviewHead(context.Context, MRRef) (ReviewRevision, error)
	ReviewDiff(context.Context, ReviewRevision) (string, error)
}

type CLI struct{ GH string }

type cappedOutput struct {
	buffer bytes.Buffer
	limit  int
}

func (o *cappedOutput) Write(p []byte) (int, error) {
	if len(p) > o.limit-o.buffer.Len() {
		return 0, errors.New("external command output exceeded the limit")
	}
	return o.buffer.Write(p)
}

func runCLI(ctx context.Context, binary, defaultName string, args []string) (output []byte, started bool, err error) {
	if binary == "" {
		binary = defaultName
		if _, miss := exec.LookPath(binary); miss != nil {
			if home, homeErr := os.UserHomeDir(); homeErr == nil {
				binary = filepath.Join(home, ".local", "bin", binary)
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = 2 * time.Second
	buf := cappedOutput{limit: responseLimit}
	cmd.Stdout = &buf
	if cmd.Start() != nil {
		return nil, false, errors.New(defaultName + " could not start.")
	}
	if cmd.Wait() != nil {
		return nil, true, errors.New(defaultName + " did not return a usable result.")
	}
	return buf.buffer.Bytes(), true, nil
}
