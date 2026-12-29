package devicesync

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func (h *Host) stageFile(id string) string { return filepath.Join(h.DataDir, "sync-uploads", id) }

func discardUpload(st *state.State, u state.SyncUpload, now int64) bool {
	if u.FileID != "" {
		return false
	}
	d, granted := st.Sync.Device(u.Device)
	return u.ImportRequest != "" || u.Expires <= now || u.Epoch != st.Sync.DataEpoch || u.ShareEpoch != st.Sync.ShareEpoch ||
		!granted || u.Authorization != d.AuthorizationVersion
}

// PruneUploads clears stages against recovered, committed state, under the same
// lock that protects chunk writes. Published file IDs remain available for replay.
func (h *Host) PruneUploads(now time.Time) error {
	if h.DataDir == "" {
		return nil
	}
	cutoff := now.Unix()
	var discarded []string
	stageErr := h.store.ReadSync(func(view state.SyncReader) error {
		for id, u := range view.State.Sync.Uploads {
			if discardUpload(view.State, u, cutoff) {
				discarded = append(discarded, id)
			}
		}
		return h.pruneUploadStages(view.State, cutoff)
	})
	if len(discarded) == 0 {
		return stageErr
	}
	return errors.Join(stageErr, h.store.Update("sync.upload.pruned", "", "", func(st *state.State) error {
		for _, id := range discarded {
			if u, exists := st.Sync.Uploads[id]; exists && discardUpload(st, u, cutoff) {
				delete(st.Sync.Uploads, id)
			}
		}
		return nil
	}))
}

func (h *Host) pruneUploadStages(st *state.State, now int64) error {
	dir := h.stageFile("")
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("upload staging path is not a directory")
	}
	stages, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer stages.Close()
	entries, err := fs.ReadDir(stages.FS(), ".")
	if err != nil {
		return err
	}
	var failures []error
	for _, entry := range entries {
		id := entry.Name()
		if !entry.Type().IsRegular() || len(id) != 32 || !safeToken(id) {
			continue
		}
		if u, exists := st.Sync.Uploads[id]; exists && u.FileID == "" && !discardUpload(st, u, now) {
			continue
		}
		if err := stages.Remove(id); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, fmt.Errorf("remove upload stage: %w", err))
		}
	}
	return errors.Join(failures...)
}

func authorizeUpload(st *state.State, d state.SyncDevice, conversation, epoch string) error {
	c, err := conversationAccess(st, d, conversation, state.SyncFiles)
	if err != nil {
		return err
	}
	if !d.Has(c.BotID, state.SyncSend) {
		return state.ErrSyncForbidden
	}
	if epoch != st.Sync.DataEpoch {
		return state.ErrSyncEpoch
	}
	if st.Sync.RecoveryID != "" && st.EnvironmentHold != "" {
		return state.ErrSyncContext
	}
	return nil
}

func (h *Host) createUpload(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
	var input struct {
		ID           string `json:"uploadId"`
		Epoch        string `json:"expectedDataEpoch"`
		Conversation string `json:"conversationId"`
		Name         string `json:"name"`
		Checksum     string `json:"checksum"`
		Size         int64  `json:"size"`
	}
	if h.DataDir == "" || decode(raw, &input) != nil || len(input.ID) != 32 || !safeToken(input.ID) ||
		input.Size < 0 || input.Size > 20<<20 || len(input.Checksum) != 64 || !safeToken(input.Checksum) ||
		len(input.Name) == 0 || len(input.Name) > 240 || filepath.Base(input.Name) != input.Name {
		writeError(w, 400, "invalid_upload")
		return
	}
	var offset int64
	err := h.store.Update("sync.upload.created", input.Conversation, "", func(st *state.State) error {
		d, ok := p.current(st)
		if !ok {
			return state.ErrSyncForbidden
		}
		if err := authorizeUpload(st, d, input.Conversation, input.Epoch); err != nil {
			return err
		}
		for id, u := range st.Sync.Uploads {
			if u.FileID == "" && u.Expires <= time.Now().Unix() {
				if id != input.ID {
					_ = os.Remove(h.stageFile(id))
				}
				delete(st.Sync.Uploads, id)
			}
		}
		if prior, ok := st.Sync.Uploads[input.ID]; ok {
			if prior.Device != d.ID || prior.Conversation != input.Conversation || prior.Checksum != input.Checksum ||
				prior.Size != input.Size || prior.Name != input.Name || prior.ImportRequest != "" || prior.ShareEpoch != st.Sync.ShareEpoch || prior.Authorization != d.AuthorizationVersion {
				return state.ErrSyncConflict
			}
			if prior.FileID != "" {
				offset = prior.Size
				return nil
			}
			info, err := os.Stat(h.stageFile(input.ID))
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() > prior.Size {
				return state.ErrSyncConflict
			}
			offset = info.Size()
			return nil
		}
		var staging int64
		var unfinished int
		// Completed uploads retain their file ID for completion retries.
		for _, u := range st.Sync.Uploads {
			if u.FileID == "" {
				unfinished++
				staging += u.Size
			}
		}
		if unfinished >= 5000 || staging+input.Size > 200<<20 {
			return errors.New("upload_quota")
		}
		if err := os.Remove(h.stageFile(input.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if st.Sync.Uploads == nil {
			st.Sync.Uploads = map[string]state.SyncUpload{}
		}
		st.Sync.Uploads[input.ID] = state.SyncUpload{ID: input.ID, Device: d.ID, Conversation: input.Conversation, Epoch: input.Epoch,
			ShareEpoch: st.Sync.ShareEpoch, Authorization: d.AuthorizationVersion,
			Name: input.Name, Size: input.Size, Checksum: input.Checksum, Expires: time.Now().Add(time.Hour).Unix()}
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, struct {
		ID     string `json:"uploadId"`
		Offset int64  `json:"offset"`
	}{ID: input.ID, Offset: offset})
}

func uploadAccess(st *state.State, p principal, id, epoch string) (state.SyncUpload, error) {
	d, ok := p.current(st)
	if !ok {
		return state.SyncUpload{}, state.ErrSyncForbidden
	}
	if epoch != st.Sync.DataEpoch {
		return state.SyncUpload{}, state.ErrSyncEpoch
	}
	u := st.Sync.Uploads[id]
	if u.ImportRequest != "" || u.Device != d.ID || u.Epoch != epoch || u.ShareEpoch != st.Sync.ShareEpoch ||
		u.Authorization != d.AuthorizationVersion || u.FileID == "" && u.Expires <= time.Now().Unix() {
		return state.SyncUpload{}, state.ErrSyncForbidden
	}
	if err := authorizeUpload(st, d, u.Conversation, epoch); err != nil {
		return state.SyncUpload{}, err
	}
	return u, nil
}

func (h *Host) uploadChunk(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 || offset > 20<<20 || len(raw) > 1<<20 {
		writeError(w, 400, "invalid_chunk")
		return
	}
	var stored int64
	err = h.store.ReadSync(func(s state.SyncReader) error {
		u, err := uploadAccess(s.State, p, r.PathValue("id"), r.URL.Query().Get("expectedDataEpoch"))
		if err != nil {
			return err
		}
		if u.FileID != "" {
			stored = u.Size
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(h.stageFile(u.ID)), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(h.stageFile(u.ID), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		stored = info.Size()
		if offset > stored || offset+int64(len(raw)) > u.Size {
			return state.ErrSyncConflict
		}
		if offset < stored {
			existing := make([]byte, len(raw))
			if _, err := f.ReadAt(existing, offset); err != nil || !bytes.Equal(existing, raw) {
				return state.ErrSyncConflict
			}
			return nil
		}
		if _, err := f.WriteAt(raw, offset); err != nil {
			_ = f.Truncate(stored)
			return err
		}
		if err := f.Sync(); err != nil {
			_ = f.Truncate(stored)
			return err
		}
		stored += int64(len(raw))
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"offset": stored})
}

func (h *Host) completeUpload(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
	var input struct {
		Epoch string `json:"expectedDataEpoch"`
	}
	if decode(raw, &input) != nil {
		writeError(w, 400, "invalid_request")
		return
	}
	var fileID, published string
	err := h.store.Update("sync.upload.completed", "", "", func(st *state.State) error {
		u, err := uploadAccess(st, p, r.PathValue("id"), input.Epoch)
		if err != nil {
			return err
		}
		if u.FileID != "" {
			fileID = u.FileID
			return nil
		}
		data, err := h.readStagedUpload(u)
		if err != nil {
			return err
		}
		file, dest, err := h.writeStagedAttachment(u, data)
		if err != nil {
			return err
		}
		published = dest
		st.Files = append(st.Files, file)
		fileID, u.FileID = file.ID, file.ID
		st.Sync.Uploads[u.ID] = u
		return nil
	})
	if err != nil {
		if published != "" && !state.KeepStagedResource(true, err) {
			_ = os.Remove(published)
		}
		commandError(w, err)
		return
	}
	_ = os.Remove(h.stageFile(r.PathValue("id")))
	writeJSON(w, 200, map[string]string{"fileId": fileID})
}

func (h *Host) readStagedUpload(u state.SyncUpload) ([]byte, error) {
	f, err := os.Open(h.stageFile(u.ID))
	if u.Size == 0 && errors.Is(err, os.ErrNotExist) {
		if u.Checksum != digest(nil) {
			return nil, state.ErrSyncConflict
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, u.Size+1))
	if err != nil || int64(len(data)) != u.Size || digest(data) != u.Checksum {
		return nil, state.ErrSyncConflict
	}
	return data, nil
}

func (h *Host) writeStagedAttachment(u state.SyncUpload, data []byte) (state.StoredFile, string, error) {
	file, dest, err := workspace.WriteAttachmentBytes(filepath.Join(h.DataDir, "files"), state.ID(), u.Name, data)
	if err != nil {
		return state.StoredFile{}, "", err
	}
	file.ConversationID, file.Created = u.Conversation, state.Now()
	return state.StoredFile{File: file, LocalPath: dest}, dest, nil
}
