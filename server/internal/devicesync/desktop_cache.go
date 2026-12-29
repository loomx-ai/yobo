package devicesync

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"

	peerclient "yobo/server/internal/devicesync/client"
)

const (
	desktopEntryLimit = 32 << 20
	// History stores row envelopes and replayed values in addition to the host snapshot values.
	desktopHistoryEntryLimit = 160 << 20
	desktopRecentCacheBudget = 64 << 20
	desktopSavedCacheBudget  = 512 << 20
)

func (h *Host) desktopCacheKey(profile, id string, create bool) (cipher.AEAD, error) {
	name := "sync-desktop-cache:" + profile + ":" + id
	encoded, err := h.vault.Get(name)
	if errors.Is(err, keyring.ErrNotFound) && create {
		key := make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		encoded = encoding.EncodeToString(key)
		err = h.vault.Set(name, encoded)
	}
	if err != nil {
		return nil, err
	}
	key, err := encoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (h *Host) desktopCache(w http.ResponseWriter, r *http.Request) {
	profile := r.PathValue("profile")
	id := r.PathValue("id")
	name := r.PathValue("entry")
	trimmed := strings.TrimSuffix(name, "/")
	if h.DataDir == "" || len(profile) != 64 || !safeToken(profile) || len(id) > 64 || !safeToken(id) || len(name) > 400 {
		writeError(w, 400, "invalid_request")
		return
	}
	for part := range strings.SplitSeq(trimmed, "/") {
		if len(part) > 125 || !safeToken(part) || (part == "" && trimmed != "") {
			writeError(w, 400, "invalid_request")
			return
		}
	}
	if r.Method != http.MethodDelete && (name == "" || trimmed != name) {
		writeError(w, 400, "invalid_request")
		return
	}
	directory := filepath.Join(h.DataDir, "device-cache", profile, id)
	target := filepath.Join(directory, name)
	h.desktopCacheMu.Lock()
	defer h.desktopCacheMu.Unlock()
	if owner := r.Header.Get("X-Yobo-Cache-Profile"); strings.HasPrefix(owner, "peer-") && r.Method != http.MethodDelete {
		if authority := h.group.authority.Load(); authority == nil || authority.caches[id] != owner || digest([]byte(owner)) != profile {
			writeError(w, 403, "access_revoked")
			return
		}
	}
	var err error
	switch r.Method {
	case http.MethodGet:
		err = h.readDesktopCache(w, profile, id, name, directory, target+".cache")
	case http.MethodPut:
		if r.Header.Get("X-Yobo-Consume-Draft") == "true" {
			scope, ok := strings.CutPrefix(name, "outbox/")
			if !ok || scope == "" || strings.Contains(scope, "/") || r.Header.Get("Content-Type") != "application/json" {
				writeError(w, 400, "invalid_request")
				return
			}
		}
		err = h.writeDesktopCache(w, r, profile, id, name, directory, target+".cache")
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
	case http.MethodDelete:
		keepOutgoing := name == "" && r.URL.Query().Get("keepOutgoing") == "true"
		if keepOutgoing {
			err = peerclient.ResetEpoch(directory)
		} else {
			err = peerclient.DeleteCache(directory, target, name)
		}
		if err == nil && name == "" && !keepOutgoing {
			err = h.vault.Delete("sync-desktop-cache:" + profile + ":" + id)
			if errors.Is(err, keyring.ErrNotFound) {
				err = nil
			}
		}
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		writeError(w, 405, "invalid_request")
		return
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, keyring.ErrNotFound) {
		writeError(w, 404, "cache_missing")
	} else if err != nil {
		writeError(w, 507, "storage_unavailable")
	}
}

func cacheAAD(profile, id, name string) []byte { return []byte(profile + "/" + id + "/" + name) }

func (h *Host) readDesktopCache(w http.ResponseWriter, profile, id, name, directory, legacy string) error {
	raw, err := h.openDesktopCacheEntry(profile, id, name, directory, legacy)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	if raw[0] == 1 {
		w.Header().Set("Content-Type", "application/octet-stream")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	_, _ = w.Write(raw[1:])
	return nil
}

func (h *Host) openDesktopCacheEntry(profile, id, name, directory, legacy string) ([]byte, error) {
	encoded, err := peerclient.ReadCache(directory, name)
	if legacy != "" && (errors.Is(err, os.ErrNotExist) || errors.Is(err, sql.ErrNoRows)) {
		encoded, err = os.ReadFile(legacy)
	}
	if err != nil {
		return nil, err
	}
	key, err := h.desktopCacheKey(profile, id, false)
	if err != nil {
		return nil, err
	}
	if len(encoded) < key.NonceSize()+key.Overhead()+1 {
		return nil, errors.New("cache decryption failed")
	}
	nonce, ciphertext := encoded[:key.NonceSize()], encoded[key.NonceSize():]
	raw, err := key.Open(ciphertext[:0], nonce, ciphertext, cacheAAD(profile, id, name))
	if err != nil {
		return nil, errors.New("cache decryption failed")
	}
	return raw, nil
}

func (h *Host) writeDesktopCache(w http.ResponseWriter, r *http.Request, profile, id, name, directory, legacy string) error {
	limit := desktopEntryLimit
	if strings.HasPrefix(name, "history/") {
		limit = desktopHistoryEntryLimit
	}
	if r.ContentLength > int64(limit) {
		return &http.MaxBytesError{Limit: int64(limit)}
	}
	key, err := h.desktopCacheKey(profile, id, true)
	if err != nil {
		return err
	}
	prefix := key.NonceSize() + 1
	body := http.MaxBytesReader(w, r.Body, int64(limit))
	buffer, err := readDesktopCacheEntry(body, r.ContentLength, prefix, key.Overhead(), limit)
	if err != nil {
		return err
	}
	nonce := buffer[:key.NonceSize()]
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	if r.Header.Get("Content-Type") == "application/octet-stream" {
		buffer[key.NonceSize()] = 1
	}
	// The nonce prefix matches existing entries. Keep the plaintext and ciphertext in the same buffer.
	ciphertext := key.Seal(nonce, nonce, buffer[key.NonceSize():], cacheAAD(profile, id, name))
	db, err := peerclient.OpenCache(directory, true)
	if err != nil {
		return err
	}
	defer db.Close()
	var draft *peerclient.DraftReplacement
	if r.Header.Get("X-Yobo-Consume-Draft") == "true" {
		draftName := "draft/" + strings.TrimPrefix(name, "outbox/")
		draftNonce := make([]byte, key.NonceSize())
		if _, err := rand.Read(draftNonce); err != nil {
			return err
		}
		// An encrypted empty value also supersedes a draft in the legacy file cache.
		draft = &peerclient.DraftReplacement{Name: draftName, Ciphertext: key.Seal(draftNonce, draftNonce, []byte{0, '"', '"'}, cacheAAD(profile, id, draftName))}
	}
	if err := peerclient.StoreCache(db, name, ciphertext, desktopRecentCacheBudget, desktopSavedCacheBudget, draft); err != nil {
		return err
	}
	// Once SQLite commits, legacy cleanup cannot change the outcome of the write.
	_ = os.Remove(legacy)
	if draft != nil {
		_ = os.Remove(filepath.Join(directory, draft.Name) + ".cache")
	}
	return nil
}

// Use the HTTP length to reserve the final buffer once. A chunked request grows within the same entry limit.
func readDesktopCacheEntry(body io.Reader, length int64, prefix, overhead, limit int) ([]byte, error) {
	if length >= 0 {
		size := prefix + int(length)
		buffer := make([]byte, size, size+overhead)
		_, err := io.ReadFull(body, buffer[prefix:])
		if err != nil {
			return nil, err
		}
		if _, err = io.CopyN(io.Discard, body, 1); !errors.Is(err, io.EOF) {
			if err == nil {
				err = errors.New("cache body does not match its length")
			}
			return nil, err
		}
		return buffer, nil
	}
	buffer := make([]byte, prefix, prefix+min(limit, 32<<10)+overhead)
	for len(buffer) < prefix+limit {
		available := cap(buffer) - len(buffer) - overhead
		if available == 0 {
			available = min(prefix+limit-len(buffer), max(32<<10, len(buffer)/2))
			expanded := make([]byte, len(buffer), len(buffer)+available+overhead)
			copy(expanded, buffer)
			buffer = expanded
		}
		available = min(available, prefix+limit-len(buffer))
		n, err := body.Read(buffer[len(buffer) : len(buffer)+available])
		buffer = buffer[:len(buffer)+n]
		if errors.Is(err, io.EOF) {
			return buffer, nil
		}
		if err != nil {
			return nil, err
		}
	}
	if _, err := io.CopyN(io.Discard, body, 1); !errors.Is(err, io.EOF) {
		if err == nil {
			err = &http.MaxBytesError{Limit: int64(limit)}
		}
		return nil, err
	}
	return buffer, nil
}
