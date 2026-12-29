package state

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"
)

// MarkRead owns a bounded mutation. It shares immutable payloads with older
// snapshots, replacing only the message slice and (for peers) receipt map.
// As in ReadSync, Before is read-only. After may only insert the receipt.
func (s *Store) MarkRead(conversation string, ids []string, guard *SyncTransaction) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkpointErr != nil {
		return s.checkpointErr
	}
	next := s.state
	if guard != nil {
		proceed, err := guard.Before(&next)
		if err != nil || !proceed {
			return err
		}
		next.Sync.Receipts = maps.Clone(next.Sync.Receipts)
	}
	var rows []historyChange
	for _, id := range ids {
		i, ok := s.messageIndex[id]
		if !ok || !next.Messages[i].Unread || next.Messages[i].ConversationID != conversation {
			continue
		}
		if len(rows) == 0 {
			next.Messages = slices.Clone(next.Messages)
		}
		next.Messages[i].Unread = false
		rows = append(rows, historyChange{"message", i, id, conversation, next.Sync.MessagePositions[id], &next.Messages[i]})
	}
	if len(rows) == 0 && guard == nil {
		return nil
	}
	if err := s.state.guardMigrationWrites(&next); err != nil {
		return err
	}
	var body []byte
	if guard != nil {
		if err := guard.After(&next, SyncReceipt{ConversationID: conversation}); err != nil {
			return err
		}
		for key, receipt := range next.Sync.Receipts {
			if receipt.CommittedCursor == 0 {
				receipt.CommittedCursor = s.sequence + 1
				next.Sync.Receipts[key] = receipt
			}
		}
		var err error
		if body, err = json.Marshal(rootOf(next)); err != nil {
			return err
		}
	}
	return s.commitLocked("messages.read", conversation, "", next, rows, body, true)
}

// The published projection already contains all redactions and rich message
// fields. Change only the unread flag and its owning main-conversation count.
func persistReadSync(tx *sql.Tx, st *State, rows []historyChange, seq int64, now time.Time) error {
	if !st.Sync.Enabled && !st.Sync.PeerEnabled {
		return nil
	}
	after := map[string]SyncObject{}
	const lookup = "SELECT kind,id,bot,conversation,position,permission,revision,value FROM sync_objects WHERE kind=? AND id=?"
	counts := map[string]int{}
	for _, r := range rows {
		o, err := readSyncObject(tx.QueryRow(lookup, "message", r.id))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} // hidden routine receipt
		if err != nil {
			return err
		}
		if o.ConversationID != r.scope {
			return errors.New("Invalid message projection scope.")
		}
		var value map[string]json.RawMessage
		if err = json.Unmarshal(o.Value, &value); err != nil {
			return err
		}
		if string(value["unread"]) != "true" {
			continue
		}
		value["unread"] = json.RawMessage("false")
		o.Value, err = json.Marshal(value)
		if err != nil {
			return err
		}
		o.createdTime = st.Messages[r.ordinal].Created
		after["message/"+o.ID] = o
		if c := st.MainConversation(o.BotID); c != nil && c.ID == o.ConversationID {
			counts[o.BotID]++
		}
	}
	for id, n := range counts {
		o, err := readSyncObject(tx.QueryRow(lookup, "bot", id))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		var value map[string]json.RawMessage
		if err = json.Unmarshal(o.Value, &value); err != nil {
			return err
		}
		var unread int
		if err = json.Unmarshal(value["unread"], &unread); err != nil {
			return err
		}
		value["unread"], _ = json.Marshal(max(0, unread-n))
		o.Value, err = json.Marshal(value)
		if err != nil {
			return err
		}
		after["bot/"+id] = o
	}
	return persistProjection(tx, st, seq, now, nil, after)
}
