package devicesync

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"yobo/server/internal/chat"
	peerclient "yobo/server/internal/devicesync/client"
	"yobo/server/internal/loomxaccount"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

var (
	errReferenceOffline = errors.New("reference_unavailable")
	errReferenceExpired = errors.New("reference_expired")
)

const maxSignedManifestBytes = 1 << 20

type signedPackage struct {
	Manifest  string `json:"manifest"`
	Signature string `json:"signature"`
}

func signed(key ed25519.PrivateKey, name string, value any) signedPackage {
	raw, _ := json.Marshal(value)
	data := encoding.EncodeToString(raw)
	return signedPackage{data, encoding.EncodeToString(ed25519.Sign(key, []byte(name+"\n"+data)))}
}

func verified(key, name string, input signedPackage, value any) bool {
	public, _ := encoding.DecodeString(key)
	signature, _ := encoding.DecodeString(input.Signature)
	raw, err := encoding.DecodeString(input.Manifest)
	return err == nil && len(public) == ed25519.PublicKeySize && len(raw) <= maxSignedManifestBytes &&
		ed25519.Verify(public, []byte(name+"\n"+input.Manifest), signature) && decode(raw, value) == nil
}

const (
	referencePageSize  = 50
	referencePageBytes = 48 << 10
)

func hasReferenceFile(query url.Values) bool {
	return query.Has("file") || query.Has("version") || query.Has("message")
}

func referenceBoundary(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || at.Year() < 1970 || at.Year() >= 2262 {
		return time.Time{}, errors.New("invalid_reference")
	}
	return at, nil
}

func (h *Host) createReference(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Conversation string `json:"conversationId"`
		Target       string `json:"targetEnvironmentId"`
		Key          string `json:"targetPublicKey"`
		TargetEpoch  string `json:"targetDataEpoch,omitempty"`
		IncludeNew   bool   `json:"includeNew"`
		From         string `json:"from,omitempty"`
		Before       string `json:"before,omitempty"`
		Files        bool   `json:"files,omitempty"`
		Lifetime     int64  `json:"lifetimeSeconds,omitempty"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &input) != nil {
		writeError(w, 400, "invalid_reference")
		return
	}
	from, fromErr := referenceBoundary(input.From)
	before, beforeErr := referenceBoundary(input.Before)
	publicKey, keyErr := encoding.DecodeString(input.Key)
	now := time.Now().UTC()
	if input.Lifetime == 0 {
		input.Lifetime = 24 * 60 * 60
	}
	if len(input.Target) != 32 || !safeToken(input.Target) || keyErr != nil || len(publicKey) != ed25519.PublicKeySize ||
		input.TargetEpoch != "" && (len(input.TargetEpoch) != 32 || !safeToken(input.TargetEpoch)) ||
		fromErr != nil || beforeErr != nil || !before.IsZero() && !from.Before(before) ||
		input.Lifetime < 60 || input.Lifetime > 30*24*60*60 {
		writeError(w, 400, "invalid_reference")
		return
	}
	h.mu.Lock()
	route, certificate := h.LANURL, h.lanCA
	h.mu.Unlock()
	var result signedPackage
	err = h.store.UpdateWithSequence("sync.reference.approved", input.Conversation, "", func(st *state.State, sequence int64) error {
		s := &st.Sync
		c := st.Conversation(input.Conversation)
		if c == nil || !s.Enabled || !slices.Contains(s.SharedBots, c.BotID) || input.Target == s.EnvironmentID {
			return state.ErrSyncForbidden
		}
		if s.OwnerSubject != "" {
			route, certificate = loomxaccount.DevicesOrigin+"/v1/environments/"+s.EnvironmentID, ""
		}
		if route == "" {
			return errReferenceOffline
		}
		key, err := h.hostKey(s.EnvironmentID, false)
		if err != nil {
			return err
		}
		ref := state.SyncReference{ID: state.ID(), SourceEnvironment: s.EnvironmentID, SourceKey: s.HostPublicKey,
			SourceRoute: route, SourceCA: certificate, Conversation: c.ID, TargetEnvironment: input.Target, TargetKey: input.Key,
			ShareEpoch: s.ShareEpoch, DataEpoch: s.DataEpoch, TargetDataEpoch: input.TargetEpoch, IncludeNew: input.IncludeNew, Files: input.Files, Expires: now.Unix() + input.Lifetime}
		if !input.IncludeNew {
			ref.ThroughSequence = sequence
		}
		if !from.IsZero() {
			ref.From = from.UTC().Format(time.RFC3339Nano)
		}
		if !before.IsZero() {
			ref.Before = before.UTC().Format(time.RFC3339Nano)
		}
		if s.References == nil {
			s.References = map[string]state.SyncReference{}
		}
		for id, prior := range s.References {
			if prior.Expires <= now.Unix() {
				delete(s.References, id)
			}
		}
		if len(s.References) >= 60 {
			return errors.New("reference_quota")
		}
		s.References[ref.ID] = ref
		result = signed(key, "yobo-reference/1", ref)
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 201, result)
}

func (h *Host) revokeReference(w http.ResponseWriter, r *http.Request) {
	err := h.store.Update("sync.reference.revoked", "", "", func(st *state.State) error {
		delete(st.Sync.References, r.PathValue("id"))
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (h *Host) importReference(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Bot       string        `json:"botId"`
		SourceKey string        `json:"sourcePublicKey"`
		Reference signedPackage `json:"reference"`
	}
	raw, err := body(w, r)
	var ref state.SyncReference
	if err != nil || decode(raw, &input) != nil || !verified(input.SourceKey, "yobo-reference/1", input.Reference, &ref) ||
		ref.SourceKey != input.SourceKey || len(ref.ID) != 32 || !safeToken(ref.ID) || !validReferenceRoute(ref) {
		writeError(w, 400, "invalid_reference")
		return
	}
	err = h.store.Update("sync.reference.imported", "", "", func(st *state.State) error {
		s := &st.Sync
		if !s.Enabled || !slices.Contains(s.SharedBots, input.Bot) || st.Bot(input.Bot) == nil ||
			ref.TargetEnvironment != s.EnvironmentID || ref.TargetKey != s.HostPublicKey || ref.Expires <= time.Now().Unix() {
			return state.ErrSyncForbidden
		}
		if (ref.TargetDataEpoch != "" || s.RecoveryID != "") && ref.TargetDataEpoch != s.DataEpoch {
			return state.ErrSyncEpoch
		}
		if prior, ok := s.Handoffs[ref.ID]; ok {
			if prior.BotID != input.Bot {
				return state.ErrSyncConflict
			}
			return nil
		}
		if s.Handoffs == nil {
			s.Handoffs = map[string]state.SyncHandoff{}
		}
		s.Handoffs[ref.ID] = state.SyncHandoff{ID: ref.ID, BotID: input.Bot, SourceEnvironment: ref.SourceEnvironment,
			SourceConversation: ref.Conversation, Reference: &ref}
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 201, map[string]string{"handoffId": ref.ID})
}

func validReferenceRoute(ref state.SyncReference) bool {
	return ValidLANURL(ref.SourceRoute) || ref.SourceRoute == loomxaccount.DevicesOrigin+"/v1/environments/"+ref.SourceEnvironment
}

type referencePage struct {
	Context string          `json:"context"`
	Before  string          `json:"before,omitempty"`
	Files   []referenceFile `json:"files,omitempty"`
}

type referenceFile struct {
	Message  string `json:"messageId,omitempty"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Checksum string `json:"checksum"`
	Size     int64  `json:"size"`
}

func (h *Host) readReference(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var ref state.SyncReference
	var ownerSubject, ownerSession string
	_ = h.store.ReadSync(func(s state.SyncReader) error {
		ref = s.State.Sync.References[id]
		ownerSubject, ownerSession = s.State.Sync.OwnerSubject, s.State.Sync.OwnerSession
		return nil
	})
	origin := r.Header.Get("Origin")
	d := state.SyncDevice{ID: ref.TargetEnvironment, PublicKey: ref.TargetKey, Origin: origin}
	if ref.ID == "" || !validOrigin(origin) || d.ID != r.Header.Get("X-Yobo-Device") || !h.verifyProof(r, nil, d, ref.SourceEnvironment) {
		writeError(w, 403, "access_revoked")
		return
	}
	if ownerSubject != "" {
		writeError(w, 403, "access_revoked")
		return
	}
	permitted := func(st *state.State) error {
		s := st.Sync
		c := st.Conversation(ref.Conversation)
		if c == nil || !s.Enabled || !slices.Contains(s.SharedBots, c.BotID) || s.References[id] != ref ||
			s.OwnerSubject != ownerSubject || s.OwnerSession != ownerSession || s.HostPublicKey != ref.SourceKey ||
			s.EnvironmentID != ref.SourceEnvironment || s.DataEpoch != ref.DataEpoch || s.ShareEpoch != ref.ShareEpoch {
			return state.ErrSyncForbidden
		}
		if ref.Expires <= time.Now().Unix() {
			return errReferenceExpired
		}
		return nil
	}
	if hasReferenceFile(r.URL.Query()) {
		h.readReferenceFile(w, r, ref, permitted)
		return
	}
	var result referencePage
	err := h.store.ReadSync(func(reader state.SyncReader) error {
		if err := permitted(reader.State); err != nil {
			return err
		}
		before := r.URL.Query().Get("before")
		if len(before) > 256 {
			return errors.New("invalid_reference_cursor")
		}
		items, err := reader.ReferenceMessages(ref, before, referencePageSize+1)
		if err != nil {
			return err
		}
		files := make(map[string]state.StoredFile)
		if ref.Files {
			for _, file := range reader.State.Files {
				if file.ConversationID == ref.Conversation && file.Checksum != "" {
					files[file.ID] = file
				}
			}
		}
		parts := make([]string, 0, referencePageSize)
		size := 0
		for i, row := range items {
			var message chat.Message
			if err := json.Unmarshal(row.Value, &message); err != nil {
				return err
			}
			part := referenceContextLine(message)
			if i == referencePageSize || (i > 0 && size+len(part)+1 > referencePageBytes) {
				result.Before = items[i-1].Position
				break
			}
			parts = append(parts, part)
			size += len(part)
			if i > 0 {
				size++
			}
			for _, id := range message.Files {
				if file, ok := files[id]; ok {
					result.Files = append(result.Files, referenceFile{Message: message.ID, ID: id, Name: file.Name, Checksum: file.Checksum, Size: file.Size})
				}
			}
		}
		slices.Reverse(parts)
		result.Context = strings.Join(parts, "\n")
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func referenceContextLine(message chat.Message) string {
	row := struct {
		ID        string `json:"id"`
		Role      string `json:"role"`
		Text      string `json:"text"`
		Created   string `json:"created"`
		Truncated bool   `json:"textTruncated,omitempty"`
	}{ID: message.ID, Role: message.Role, Text: message.Text, Created: message.Created}
	encoded, _ := json.Marshal(row)
	if len(encoded) <= referencePageBytes {
		return string(encoded)
	}
	// Each source byte can expand to six bytes when escaped as JSON.
	end := min(len(message.Text), 6<<10)
	for end > 0 && end < len(message.Text) && !utf8.RuneStart(message.Text[end]) {
		end--
	}
	row.Text, row.Truncated = message.Text[:end], true
	encoded, _ = json.Marshal(row)
	return string(encoded)
}

func (h *Host) readReferenceFile(w http.ResponseWriter, r *http.Request, ref state.SyncReference, permitted func(*state.State) error) {
	query := r.URL.Query()
	messageID, fileID, checksum := query.Get("message"), query.Get("file"), query.Get("version")
	var file state.StoredFile
	access := func() error {
		return h.store.ReadSync(func(reader state.SyncReader) error {
			st := reader.State
			if err := permitted(st); err != nil {
				return err
			}
			if !ref.Files {
				return state.ErrSyncForbidden
			}
			allowed, err := reader.ReferenceAttachmentAllowed(ref, messageID, fileID)
			if err != nil {
				return err
			}
			if !allowed {
				return state.ErrSyncForbidden
			}
			for _, candidate := range st.Files {
				if candidate.ID == fileID && candidate.ConversationID == ref.Conversation && candidate.Checksum == checksum && checksum != "" {
					file = candidate
					return nil
				}
			}
			return state.ErrSyncForbidden
		})
	}
	if err := access(); err != nil {
		commandError(w, err)
		return
	}
	if !h.beginFileTransfer(w) {
		return
	}
	defer h.endFileTransfer()
	input, err := os.Open(file.LocalPath)
	if err != nil {
		writeError(w, 404, "file_version_missing")
		return
	}
	content, err := workspace.ReadLimited(input, 20<<20)
	if err != nil || int64(len(content)) != file.Size || digest(content) != checksum {
		writeError(w, 409, "file_version_changed")
		return
	}
	if err := access(); err != nil {
		commandError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", fmt.Sprintf("%q", checksum))
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
	http.ServeContent(w, r, file.Name, time.Time{}, &scopedReader{ReadSeeker: bytes.NewReader(content),
		permitted: func() bool { return r.Context().Err() == nil && access() == nil }})
}

func (h *Host) fetchReferencePage(ctx context.Context, ref state.SyncReference, before string) (referencePage, error) {
	query := url.Values{}
	if before != "" {
		query.Set("before", before)
	}
	res, err := h.requestReference(ctx, ref, query, "", "")
	if err != nil {
		return referencePage{}, err
	}
	var page referencePage
	if err := responseJSON(res, &page); err != nil {
		return referencePage{}, errReferenceOffline
	}
	return page, nil
}

func responseJSON(res *http.Response, value any) error {
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return state.ErrSyncForbidden
	}
	return json.NewDecoder(io.LimitReader(res.Body, 5<<20)).Decode(value)
}

func (h *Host) requestReference(ctx context.Context, ref state.SyncReference, query url.Values, rangeHeader, ifRange string) (*http.Response, error) {
	if ref.Expires <= time.Now().Unix() {
		return nil, errReferenceExpired
	}
	if !ValidLANURL(ref.SourceRoute) {
		return nil, errReferenceOffline
	}
	client := *desktopLANClient
	if ref.SourceCA != "" {
		root := x509.NewCertPool()
		if !root.AppendCertsFromPEM([]byte(ref.SourceCA)) {
			return nil, errReferenceOffline
		}
		transport := desktopLANClient.Transport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: root}
		transport.DisableKeepAlives = true
		client.Transport = transport
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return errReferenceOffline }
	client.Timeout = 15 * time.Second
	request := func(path string) *http.Request {
		req, _ := http.NewRequestWithContext(ctx, "GET", ref.SourceRoute+path, nil)
		return req
	}
	public, _ := encoding.DecodeString(ref.SourceKey)
	if len(public) != ed25519.PublicKeySize {
		return nil, errReferenceOffline
	}
	challenge := state.ID()
	_, certificate, err := peerclient.VerifyLAN(ctx, &client, ref.SourceRoute, ref.SourceEnvironment, ref.SourceKey, public, challenge)
	if err != nil {
		return nil, errReferenceOffline
	}
	client = *peerclient.PinLAN(&client, certificate)
	client.Transport.(*http.Transport).DisableKeepAlives = true
	client.Timeout = 15 * time.Second
	key, err := h.hostKey(ref.TargetEnvironment, false)
	if err != nil || encoding.EncodeToString(key.Public().(ed25519.PublicKey)) != ref.TargetKey {
		return nil, errReferenceOffline
	}
	now, nonce := strconv.FormatInt(time.Now().Unix(), 10), state.ID()
	path := "/sync/v1/references/" + ref.ID + "/history"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	const origin = "https://yobo.loomx.ai"
	proof := strings.Join([]string{"yobo-sync/1", ref.SourceEnvironment, ref.TargetEnvironment, origin, "GET", path, digest(nil), now, nonce}, "\n")
	req := request(path)
	req.Header.Set("Origin", origin)
	req.Header.Set("X-Yobo-Device", ref.TargetEnvironment)
	req.Header.Set("X-Yobo-Time", now)
	req.Header.Set("X-Yobo-Nonce", nonce)
	req.Header.Set("X-Yobo-Proof", encoding.EncodeToString(ed25519.Sign(key, []byte(proof))))
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
		req.Header.Set("If-Range", ifRange)
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, errReferenceOffline
	}
	switch response.StatusCode {
	case 200, 206, 404, 409, 416:
		return response, nil
	case 403:
		_ = response.Body.Close()
		return nil, state.ErrSyncForbidden
	case 410:
		_ = response.Body.Close()
		return nil, errReferenceExpired
	case http.StatusTooManyRequests:
		_ = response.Body.Close()
		return nil, errFileTransferBusy
	default:
		_ = response.Body.Close()
		return nil, errReferenceOffline
	}
}

func readableHandoff(st *state.State, d state.SyncDevice, id string) (state.SyncHandoff, error) {
	record := st.Sync.Handoffs[id]
	if record.ID == "" || !allowedBot(st, d, record.BotID, state.SyncView) ||
		len(record.Files) > 0 && !d.Has(record.BotID, state.SyncFiles) {
		return state.SyncHandoff{}, state.ErrSyncForbidden
	}
	return record, nil
}

func (h *Host) handoffRecord(p principal, id string) (record state.SyncHandoff, err error) {
	err = h.store.ReadSync(func(s state.SyncReader) error {
		d, ok := p.current(s.State)
		if !ok {
			return state.ErrSyncForbidden
		}
		var err error
		record, err = readableHandoff(s.State, d, id)
		return err
	})
	return
}

func (h *Host) readHandoff(w http.ResponseWriter, r *http.Request, p principal, _ []byte) {
	id := r.PathValue("id")
	read := func() (state.SyncHandoff, error) { return h.handoffRecord(p, id) }
	filesAllowed := func(record state.SyncHandoff) bool {
		var allowed bool
		_ = h.store.ReadSync(func(reader state.SyncReader) error {
			d, ok := p.current(reader.State)
			current := reader.State.Sync.Handoffs[record.ID]
			allowed = ok && current.BotID == record.BotID && current.Reference != nil && *current.Reference == *record.Reference &&
				allowedBot(reader.State, d, record.BotID, state.SyncView) && allowedBot(reader.State, d, record.BotID, state.SyncFiles)
			return nil
		})
		return allowed
	}
	var record state.SyncHandoff
	var files []referenceFile
	err := h.store.ReadSync(func(reader state.SyncReader) error {
		st := reader.State
		d, ok := p.current(st)
		if !ok {
			return state.ErrSyncForbidden
		}
		var err error
		record, err = readableHandoff(st, d, id)
		if err == nil && record.Reference == nil {
			files = copiedHandoffFiles(st, st.MainConversation(record.BotID), record)
		}
		return err
	})
	if err != nil {
		commandError(w, err)
		return
	}
	if record.Reference == nil {
		writeJSON(w, 200, referencePage{Context: record.Context, Files: files})
		return
	}
	h.serveHandoff(w, r, record, read, filesAllowed)
}

func copiedHandoffFiles(st *state.State, conversation *chat.Conversation, record state.SyncHandoff) []referenceFile {
	if conversation == nil || len(record.Files) == 0 {
		return nil
	}
	var files []referenceFile
	for _, file := range st.Files {
		if file.ConversationID == conversation.ID && slices.Contains(record.Files, file.ID) {
			files = append(files, referenceFile{ID: file.ID, Name: file.Name, Checksum: file.Checksum, Size: file.Size})
		}
	}
	return files
}

func (h *Host) serveHandoff(w http.ResponseWriter, r *http.Request, record state.SyncHandoff, read func() (state.SyncHandoff, error), canReadFiles func(state.SyncHandoff) bool) {
	filesAllowed := func() bool { return canReadFiles(record) }
	query := r.URL.Query()
	if hasReferenceFile(query) {
		if !record.Reference.Files || !filesAllowed() {
			commandError(w, state.ErrSyncForbidden)
			return
		}
		if !h.beginFileTransfer(w) {
			return
		}
		defer h.endFileTransfer()
		params := url.Values{"file": {query.Get("file")}, "message": {query.Get("message")}, "version": {query.Get("version")}}
		file, err := h.requestReference(r.Context(), *record.Reference, params, r.Header.Get("Range"), r.Header.Get("If-Range"))
		if err != nil {
			commandError(w, err)
			return
		}
		defer file.Body.Close()
		if !filesAllowed() {
			commandError(w, state.ErrSyncForbidden)
			return
		}
		for _, name := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag"} {
			if value := file.Header.Get(name); value != "" {
				w.Header().Set(name, value)
			}
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
		w.WriteHeader(file.StatusCode)
		_, _ = io.Copy(w, &referenceFileStream{Reader: file.Body, permitted: filesAllowed})
		return
	}
	result, err := h.fetchReferencePage(r.Context(), *record.Reference, query.Get("before"))
	if err != nil {
		commandError(w, err)
		return
	}
	if _, err = read(); err != nil {
		commandError(w, err)
		return
	}
	if !filesAllowed() {
		result.Files = nil
	}
	writeJSON(w, 200, result)
}

type referenceFileStream struct {
	io.Reader
	permitted func() bool
}

func (r *referenceFileStream) Read(data []byte) (int, error) {
	if !r.permitted() {
		return 0, state.ErrSyncForbidden
	}
	return r.Reader.Read(data)
}
