package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/engine"
	"yobo/server/internal/process"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func workerTools() []engine.ToolSpec {
	return []engine.ToolSpec{reportWorkTool(),
		{Name: "list_files", Description: "List one level of files in the authorized working directory.", Schema: schema(object{"path": field("Relative directory; use . for the root")}, "path")},
		{Name: "read_file", Description: "Read a text file up to 128 KiB. Use attachment:ID to read an authorized attachment.", Schema: schema(object{"path": field("Relative path or attachment:ID")}, "path")},
		readBatchTool(),
		{Name: "write_file", Description: "Create or replace a UTF-8 file after approval and a file version check. This also publishes the file. Use the returned artifact ID for delivery.", Schema: schema(object{"path": field("Relative path within the working directory"), "content": field("Complete file contents")}, "path", "content")},
		{Name: "run_command", Description: "Run a local command in the working directory with the host environment after per-command user approval. Times out after 120 seconds.", Schema: schema(object{"command": field("Exact command text")}, "command")},
		{Name: "publish_file", Description: "Register an existing file as a deliverable when you need an artifact ID. For DingTalk, set as_voice to send an audio file as a playable voice message.", Schema: schema(object{"path": field("Relative path within the working directory"), "as_voice": object{"type": "boolean"}}, "path")},
	}
}
func (a *Service) tool(ctx context.Context, r state.Run, name string, raw json.RawMessage) (result string, err error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if r.DingTalkReceipt != "" {
		st, _ := a.store.Snapshot()
		if !dingtalkchannel.RunAllowed(&st, r) {
			return "", errors.New("This tool is not authorized for this DingTalk request.")
		}
	}
	if strings.HasPrefix(name, "app_") {
		return a.connectors.Call(ctx, r, name, raw)
	}
	id := state.ID()
	if e := a.store.Update("tool.started", r.ConversationID, r.ID, func(st *state.State) error {
		v := st.Run(r.ID)
		if v == nil || terminal(v.Status) || v.Status == "cancelling" {
			return errors.New("The Run has stopped.")
		}
		v.Report = nil
		st.Tools = append(st.Tools, state.ToolRecord{ID: id, RunID: r.ID, Name: name, Input: string(raw), Status: "running", Created: state.Now()})
		return nil
	}); e != nil {
		return "", e
	}
	defer func() {
		output := result
		status := "completed"
		if err != nil {
			output = err.Error()
			status = "failed"
		}
		if len(output) > 16000 {
			output = output[:16000] + "\n... output truncated"
		}
		if e := a.store.Update("tool.finished", r.ConversationID, r.ID, func(st *state.State) error {
			if name == "report_work" {
				if v := st.Run(r.ID); v != nil && !terminal(v.Status) {
					v.ReportError = ""
					if err != nil {
						v.ReportError = err.Error()
					}
				}
			}
			for i := range st.Tools {
				if st.Tools[i].ID == id {
					st.Tools[i].Status = status
					st.Tools[i].Output = output
				}
			}
			return nil
		}); e != nil {
			err = e
		}
	}()
	if name == "report_work" {
		return a.reportWork(r, raw)
	}
	if name == "read_batch" {
		return readBatch(ctx, raw, func(tool, path string) (string, error) {
			args, _ := json.Marshal(object{"path": path})
			return a.tool(ctx, r, tool, args)
		})
	}
	args := decode(raw)
	path := str(args, "path")
	if name == "read_file" && strings.HasPrefix(path, "attachment:") {
		fid := strings.TrimPrefix(path, "attachment:")
		st, _ := a.store.Snapshot()
		if current := st.Run(r.ID); current != nil {
			r.Files = current.Files
		}
		allowed := false
		for _, f := range r.Files {
			if f == fid {
				allowed = true
			}
		}
		if !allowed {
			return "", errors.New("The attachment is not authorized for this work.")
		}
		for _, file := range st.Files {
			if file.ID == fid && file.ConversationID == r.ConversationID {
				f, e := os.Open(file.LocalPath)
				if e != nil {
					return "", e
				}
				b, e := workspace.ReadLimited(f, 20<<20)
				if e != nil {
					return "", e
				}
				if strings.EqualFold(filepath.Ext(file.Name), ".docx") {
					return workspace.DocxText(b)
				}
				if len(b) > 128<<10 {
					return "", errors.New("The text attachment exceeds 128 KiB. Split it into smaller files.")
				}
				if strings.IndexByte(string(b), 0) >= 0 {
					return "", errors.New("The attachment is binary. Provide a text version or use an approved conversion command in the working directory.")
				}
				return string(b), nil
			}
		}
		return "", errors.New("Attachment not found.")
	}
	root, e := os.OpenRoot(r.Workdir)
	if e != nil {
		return "", fmt.Errorf("The working directory is inaccessible: %w", e)
	}
	defer root.Close()
	if name != "run_command" {
		path, e = workspace.LocalPath(path)
		if e != nil {
			return "", e
		}
	}
	switch name {
	case "list_files":
		f, e := root.Open(path)
		if e != nil {
			return "", e
		}
		defer f.Close()
		entries, e := f.ReadDir(500)
		if e != nil && e != io.EOF {
			return "", e
		}
		lines := []string{}
		for _, entry := range entries {
			suffix := ""
			if entry.IsDir() {
				suffix = "/"
			}
			lines = append(lines, entry.Name()+suffix)
		}
		return strings.Join(lines, "\n"), nil
	case "read_file":
		f, e := root.Open(path)
		if e != nil {
			return "", e
		}
		b, e := workspace.ReadLimited(f, 128<<10)
		return string(b), e
	case "write_file":
		content, ok := args["content"].(string)
		if !ok || len(content) > 1<<20 {
			return "", errors.New("Content must be text and must not exceed 1 MiB.")
		}
		version, before, e := workspace.FileVersion(root, path)
		if e != nil {
			return "", e
		}
		if e = a.waitApproval(ctx, r, name, raw, version); e != nil {
			return "", e
		}
		if r.DingTalkReceipt != "" {
			unlock, err := a.dingtalk.LockRun(r)
			if err != nil {
				return "", err
			}
			defer unlock()
		}
		current, _, e := workspace.FileVersion(root, path)
		if e != nil {
			return "", e
		}
		if current != version {
			return "", errors.New("The file changed while awaiting approval. Read it again and request a new approval.")
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if e = root.MkdirAll(filepath.Dir(path), 0755); e != nil {
			return "", e
		}
		temp := filepath.Join(filepath.Dir(path), ".yobo-"+state.ID())
		f, e := root.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if e != nil {
			return "", e
		}
		defer root.Remove(temp)
		_, e = f.WriteString(content)
		if e == nil {
			e = f.Sync()
		}
		f.Close()
		if e != nil {
			return "", e
		}
		if e = root.Rename(temp, path); e != nil {
			return "", e
		}
		file, e := a.publish(root, r, path, before)
		if e != nil {
			return "", e
		}
		return "File written and published: " + path + " (file ID: " + file.ID + ")", nil
	case "publish_file":
		voice, _ := args["as_voice"].(bool)
		file, e := a.publish(root, r, path, "", voice)
		if e != nil {
			return "", e
		}
		return "File published: " + file.Name + " (file ID: " + file.ID + ")", nil
	case "run_command":
		command := strings.TrimSpace(str(args, "command"))
		if command == "" || len(command) > 16000 {
			return "", errors.New("The command is empty or too long.")
		}
		if e = a.waitApproval(ctx, r, name, raw, hash(r.Workdir)); e != nil {
			return "", e
		}
		return a.command(ctx, r.Workdir, command)
	default:
		return "", errors.New("Unknown tool.")
	}
}

func (a *Service) publish(root *os.Root, r state.Run, path, before string, voice ...bool) (workspace.File, error) {
	f, e := root.Open(path)
	if e != nil {
		return workspace.File{}, e
	}
	b, e := workspace.ReadLimited(f, workspace.MaxAttachmentBytes)
	if e != nil {
		return workspace.File{}, e
	}
	file, dest, e := workspace.WriteAttachmentBytes(filepath.Join(a.dataDir, "files"), state.ID(), path, b)
	if e != nil {
		return workspace.File{}, e
	}
	file.ConversationID, file.RunID, file.Created = r.ConversationID, r.ID, state.Now()
	file.WorkspacePath, file.Kind, file.Before = filepath.ToSlash(path), "artifact", before
	var recorded bool
	e = a.store.Update("artifact.created", r.ConversationID, r.ID, func(st *state.State) error {
		st.Files = append(st.Files, state.StoredFile{File: file, LocalPath: dest, DingTalkVoice: len(voice) != 0 && voice[0]})
		recorded = true
		v := st.Run(r.ID)
		if v != nil {
			v.Files = append(v.Files, file.ID)
		}
		return nil
	})
	if !state.KeepStagedResource(recorded, e) {
		_ = os.Remove(dest)
	}
	return file, e
}
func (a *Service) command(ctx context.Context, workdir, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	shell, err := shellCommand(ctx, command)
	if err != nil {
		return "", err
	}
	// Start checks the context. The select below owns process group cancellation.
	shell.Cancel = nil
	cmd := process.Manage(shell)
	cmd.Dir = workdir
	cmd.Env = append(os.Environ(), "PATH="+a.runtimes.Path())
	out := &boundedBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	if e := cmd.Start(); e != nil {
		return "", e
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var e error
	select {
	case e = <-done:
	case <-ctx.Done():
		// Stop the shell before a child exiting can advance its command list.
		_ = cmd.Process.Kill()
		_ = cmd.Kill()
		<-done
		return out.String(), ctx.Err()
	}
	_ = cmd.Kill()
	if e != nil {
		return "", fmt.Errorf("The command failed: %w\n%s", e, out.String())
	}
	return out.String(), nil
}
