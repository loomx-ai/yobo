package state

const referenceMessageScope = `conversation=? AND kind='message' AND (?=0 OR first_revision<=?)
	AND (?='' OR created_time>=?) AND (?='' OR created_time<?)
	AND COALESCE(json_extract(value, '$.exchangeKind'),'')=''`

func referenceScopeArguments(ref SyncReference) []any {
	from, until := syncMessageTime(ref.From), syncMessageTime(ref.Before)
	return []any{ref.Conversation, ref.ThroughSequence, ref.ThroughSequence, from, from, until, until}
}

// ReferenceMessages pages in timeline order within the signed scope.
func (r SyncReader) ReferenceMessages(ref SyncReference, before string, limit int) ([]SyncObject, error) {
	rows, err := r.db.Query(`SELECT kind,id,bot,conversation,position,permission,revision,value FROM sync_objects WHERE `+
		referenceMessageScope+` AND (?='' OR position<?) ORDER BY position DESC LIMIT ?`,
		append(referenceScopeArguments(ref), before, before, limit)...)
	if err != nil {
		return nil, err
	}
	return readSyncObjects(rows)
}

func (r SyncReader) ReferenceAttachmentAllowed(ref SyncReference, messageID, fileID string) (bool, error) {
	var allowed bool
	err := r.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sync_objects WHERE `+referenceMessageScope+`
		AND id=? AND EXISTS(SELECT 1 FROM json_each(sync_objects.value, '$.files') WHERE value=?))`,
		append(referenceScopeArguments(ref), messageID, fileID)...).Scan(&allowed)
	return allowed, err
}

// SyncReferenceInput identifies a bounded history page or an exact attachment version.
type SyncReferenceInput struct {
	Before  string `json:"before,omitempty"`
	File    string `json:"file,omitempty"`
	Message string `json:"message,omitempty"`
	Version string `json:"version,omitempty"`
	Offset  int64  `json:"offset,omitempty"`
}
