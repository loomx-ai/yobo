package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func cursorLocal(info RuntimeInfo) bool {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(info.Path)), ".exe")
	return info.Engine == "cursor" && (name == "cursor-agent-local" || name == "agent-local")
}

func (host *Host) executeCursorLocal(ctx context.Context, info RuntimeInfo, in Input) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(host.ctx, cancel)
	defer stop()
	if in.Directory == "" {
		dir, err := os.MkdirTemp("", "yobo-cursor-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
		in.Directory = dir
	}
	if in.Model == "" {
		in.Model = strings.TrimSpace(os.Getenv("CURSOR_MODEL"))
	}
	var session, answer string
	var accepted func(error)
	for {
		if len(in.ImagePaths) > 0 {
			err := errors.New("Cursor local chat only accepts text.")
			if accepted != nil {
				accepted(err)
			}
			return "", err
		}
		args := []string{"--mode", "ask", "--print", "--output-format", "stream-json", "--stream-partial-output"}
		if in.Model != "" {
			args = append(args, "--model", in.Model)
		}
		if session != "" {
			args = append(args, "--resume", session)
		}
		cmd := runtimeCommand(ctx, info.Path, args...)
		cmd.Dir = in.Directory
		cmd.Env = append(os.Environ(), "PATH="+deepseekPath(info.Path, host.runtimes.Path()))
		prompt, err := json.Marshal(object{"instructions": in.Instructions, "prompt": in.Prompt})
		if err != nil {
			return "", err
		}
		cmd.Stdin = bytes.NewReader(prompt)
		out, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if accepted != nil {
			accepted(err)
		}
		if err != nil {
			return "", err
		}
		in.inputSent(false)
		var readErr error
		answer, session, readErr = readCursorReply(out, in)
		if readErr != nil {
			_ = cmd.Kill()
		}
		waitErr := cmd.Wait()
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if waitErr != nil {
			return "", errors.New("Cursor local chat failed. Check your provider configuration and workspace trust in Cursor CLI.")
		}
		if readErr != nil {
			return "", readErr
		}
		for {
			select {
			case next, ok := <-in.Followups:
				if !ok {
					return answer, nil
				}
				if next.Selection != nil && *next.Selection != in.selection() {
					next.rejectSelection()
					continue
				}
				in.Prompt, in.ImagePaths, accepted = next.Prompt, next.ImagePaths, next.Accepted
			default:
				if in.Seal == nil || in.Seal() {
					return answer, nil
				}
				continue
			}
			break
		}
	}
}

func readCursorReply(input io.Reader, in Input) (string, string, error) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	var session, answer string
	var streamed strings.Builder
	for scanner.Scan() {
		frame := decode(scanner.Bytes())
		switch str(frame, "type") {
		case "system":
			if str(frame, "subtype") == "init" {
				session = str(frame, "session_id")
				if session != "" && in.Native != nil {
					in.Native(session)
				}
			}
		case "assistant":
			if frame["timestamp_ms"] == nil || str(frame, "session_id") != session {
				continue
			}
			for _, item := range array(obj(frame, "message"), "content") {
				part, _ := item.(object)
				if str(part, "type") == "text" {
					text := str(part, "text")
					streamed.WriteString(text)
					if in.Progress != nil {
						in.Progress(text)
					}
				}
			}
		case "result":
			if str(frame, "subtype") != "success" || frame["is_error"] == true || str(frame, "session_id") != session {
				return "", "", errors.New("Cursor local chat did not finish successfully.")
			}
			answer = str(frame, "result")
		}
	}
	if err := scanner.Err(); err != nil {
		return "", "", err
	}
	if session == "" || answer == "" || !strings.HasPrefix(answer, streamed.String()) {
		return "", "", errors.New("Cursor local chat returned an incomplete reply.")
	}
	if in.Progress != nil && len(answer) > streamed.Len() {
		in.Progress(answer[streamed.Len():])
	}
	return answer, session, nil
}
