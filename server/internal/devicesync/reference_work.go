package devicesync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"yobo/server/internal/state"
)

// ReadWorkReference grants the Worker access through its original accepted
// handoff and checks that grant again before returning the provider's data.
func (h *Host) ReadWorkReference(ctx context.Context, workID string, input state.SyncReferenceInput) (string, error) {
	files := input.File != "" || input.Message != "" || input.Version != "" || input.Offset != 0
	var ref state.SyncReference
	var mayReadFiles bool
	check := func() error {
		return h.store.ReadSync(func(reader state.SyncReader) error {
			st := reader.State
			work := st.WorkItem(workID)
			if work == nil || work.Source != "handoff" || st.EnvironmentHold != "" {
				return state.ErrSyncForbidden
			}
			transfer := st.Sync.Handoffs[work.SourceID]
			if transfer.Reference == nil || transfer.Started == nil || transfer.Started.WorkID != workID || transfer.BotID != work.BotID {
				return state.ErrSyncForbidden
			}
			if transfer.StartedBy == localHandoffOwner {
				conversation := localHandoffConversation(st, transfer.Started.ConversationID)
				if conversation == nil || conversation.BotID != work.BotID {
					return state.ErrSyncForbidden
				}
				mayReadFiles = transfer.Reference.Files
			} else {
				device, ok := st.Sync.Device(transfer.StartedBy)
				if !ok || device.Subject != "" && device.Subject != st.Sync.OwnerSubject || !allowedBot(st, device, work.BotID, state.SyncSend) {
					return state.ErrSyncForbidden
				}
				mayReadFiles = transfer.Reference.Files && allowedBot(st, device, work.BotID, state.SyncFiles)
			}
			if files && !mayReadFiles || ref.ID != "" && ref != *transfer.Reference {
				return state.ErrSyncForbidden
			}
			ref = *transfer.Reference
			return nil
		})
	}
	if err := check(); err != nil {
		return "", err
	}
	if files {
		return h.readWorkReferenceFile(ctx, ref, input, check)
	}
	page, err := h.fetchReferencePage(ctx, ref, input.Before)
	if err != nil {
		return "", err
	}
	if err := check(); err != nil {
		return "", err
	}
	if !mayReadFiles {
		page.Files = nil
	}
	if page.Context != "" {
		page.Context = "Referenced history from environment " + ref.SourceEnvironment + ", conversation " + ref.Conversation + ":\n" + page.Context
	}
	result, err := json.Marshal(page)
	return string(result), err
}

func (h *Host) readWorkReferenceFile(ctx context.Context, ref state.SyncReference, input state.SyncReferenceInput, check func() error) (string, error) {
	const chunkBytes = 8 << 10
	if input.Before != "" || input.File == "" || input.Message == "" || len(input.Version) != 64 || input.Offset < 0 || input.Offset >= 20<<20 {
		return "", errors.New("Provide the attachment ID, message ID, version, and byte offset from the authorized history.")
	}
	params := url.Values{"file": {input.File}, "message": {input.Message}, "version": {input.Version}}
	rangeHeader := fmt.Sprintf("bytes=%d-%d", input.Offset, input.Offset+chunkBytes-1)
	version := strconv.Quote(input.Version)
	res, err := h.requestReference(ctx, ref, params, rangeHeader, version)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode == 409 || res.StatusCode == 404 {
		return "", errors.New("The authorized attachment version is no longer available.")
	}
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("ETag") != version {
		return "", errors.New("The authorized attachment range is unavailable.")
	}
	var start, end, size int64
	_, err = fmt.Sscanf(res.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &size)
	if err != nil || start != input.Offset || end < start || end-start >= chunkBytes || end >= size {
		return "", errReferenceOffline
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, chunkBytes+1))
	if err != nil || int64(len(data)) != end-start+1 {
		return "", errReferenceOffline
	}
	if err := check(); err != nil {
		return "", err
	}
	encoding, content := "utf8", string(data)
	if !utf8.Valid(data) || strings.ContainsRune(content, 0) {
		encoding, content = "base64", base64.StdEncoding.EncodeToString(data)
	}
	result, err := json.Marshal(map[string]any{"encoding": encoding, "content": content, "nextOffset": end + 1, "complete": end+1 == size})
	return string(result), err
}
