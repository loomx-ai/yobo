package execution

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func (a *Service) AttachFile(id, filename string, source io.Reader) (workspace.File, error) {
	file, dest, e := workspace.WriteAttachment(filepath.Join(a.dataDir, "files"), state.ID(), filename, source)
	if e != nil {
		return workspace.File{}, e
	}
	file.ConversationID, file.Created = id, state.Now()
	var recorded bool
	e = a.store.Update("file.attached", file.ConversationID, "", func(st *state.State) error {
		if st.Conversation(file.ConversationID) == nil {
			return errors.New("Conversation not found.")
		}
		st.Files = append(st.Files, state.StoredFile{File: file, LocalPath: dest})
		recorded = true
		return nil
	})
	if !state.KeepStagedResource(recorded, e) {
		_ = os.Remove(dest)
	}
	return file, e
}

func (a *Service) File(id string) (state.StoredFile, error) {
	st, _ := a.store.Snapshot()
	for _, f := range st.Files {
		if f.ID == id {
			return f, nil
		}
	}
	return state.StoredFile{}, errors.New("File not found.")
}
