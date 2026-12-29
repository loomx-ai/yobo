package state

import (
	"database/sql"
	"errors"
	"unicode/utf8"
)

const SyncMessageTextChunkBytes = 32 << 10

var (
	ErrSyncMessageTextChanged = errors.New("message_text_changed")
	ErrSyncMessageTextOffset  = errors.New("invalid_text_offset")
)

type SyncMessageTextChunk struct {
	Text       string `json:"text"`
	NextOffset int    `json:"nextOffset"`
}

// MessageText reads exactly one authorized projection revision. The caller must
// check current conversation access and resolve any history with History first.
func (r SyncReader) MessageText(conversation, id string, revision int64, offset int, history SyncHistory, replay bool) (SyncMessageTextChunk, error) {
	var chunk SyncMessageTextChunk
	if offset < 0 {
		return chunk, ErrSyncMessageTextOffset
	}
	var source string
	args := []any{offset, SyncMessageTextChunkBytes + 1, conversation, id, revision}
	switch {
	case replay:
		if history.ID == "" || history.View || revision <= history.Sequence || revision > history.Through {
			return chunk, ErrSyncSnapshotExpired
		}
		source = "sync_changes WHERE kind='message' AND conversation=? AND id=? AND seq=? AND value IS NOT NULL"
	case history.ID != "":
		source = "sync_snapshot_objects WHERE kind='message' AND conversation=? AND id=? AND revision=? AND snapshot=?"
		args = append(args, history.ID)
	default:
		source = "sync_objects WHERE kind='message' AND conversation=? AND id=? AND revision=?"
	}
	var text []byte
	err := r.db.QueryRow(`SELECT substr(CAST(json_extract(CAST(value AS TEXT),'$.text') AS BLOB), ?+1, ?) FROM `+source, args...).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return chunk, ErrSyncMessageTextChanged
	}
	if err != nil {
		return chunk, err
	}
	end := len(text)
	if end > SyncMessageTextChunkBytes {
		end = SyncMessageTextChunkBytes
		for !utf8.RuneStart(text[end]) {
			end--
		}
	}
	if end == 0 || !utf8.Valid(text[:end]) {
		return chunk, ErrSyncMessageTextOffset
	}
	return SyncMessageTextChunk{Text: string(text[:end]), NextOffset: offset + end}, nil
}
