package devicesync

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/zalando/go-keyring"

	peerclient "yobo/server/internal/devicesync/client"
	"yobo/server/internal/state"
)

const desktopOrigin = "https://yobo.loomx.ai"

func (h *Host) desktopDeviceKey(profile string) (ed25519.PrivateKey, error) {
	h.desktopKeyMu.Lock()
	defer h.desktopKeyMu.Unlock()
	name := "sync-desktop-device:" + digest([]byte(profile))
	raw, err := h.vault.Get(name)
	if errors.Is(err, keyring.ErrNotFound) {
		_, key, generateErr := ed25519.GenerateKey(rand.Reader)
		if generateErr != nil {
			return nil, generateErr
		}
		return key, h.vault.Set(name, encoding.EncodeToString(key.Seed()))
	}
	seed, decodeErr := encoding.DecodeString(raw)
	if err != nil || decodeErr != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("device_key_unavailable")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

var desktopLANClient = peerclient.NewLAN(func(ip net.IP) (net.IP, bool) {
	return nil, privateLANIP(ip)
})

func (h *Host) desktopRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path := r.PathValue("path")
	if len(id) != 32 || !safeToken(id) || !validDesktopPath(r.Method, path) || !slices.Contains([]string{"GET", "POST", "PATCH"}, r.Method) {
		writeError(w, 400, "invalid_request")
		return
	}
	profile := r.Header.Get("X-Yobo-Profile")
	if strings.HasPrefix(profile, "peer-") {
		h.groupDesktopRequest(w, r, id, path, profile)
		return
	}
	route := r.Header.Get("X-Yobo-Route")
	keyText := r.Header.Get("X-Yobo-Host-Key")
	hostKey, err := encoding.DecodeString(keyText)
	if len(hostKey) != ed25519.PublicKeySize || err != nil || profile == "" || len(profile) > 256 {
		writeError(w, 400, "invalid_request")
		return
	}
	if !ValidLANURL(route) {
		writeError(w, 400, "invalid_route")
		return
	}
	challenge := r.URL.Query().Get("challenge")
	if path == "descriptor" && (r.Method != http.MethodGet || len(challenge) != 32 || !safeToken(challenge)) {
		writeError(w, 400, "invalid_challenge")
		return
	}
	if path != "descriptor" {
		nonce := make([]byte, 16)
		if _, err := rand.Read(nonce); err != nil {
			writeError(w, 503, "connection_failed")
			return
		}
		challenge = hex.EncodeToString(nonce)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	value, certificate, err := peerclient.VerifyLAN(ctx, h.desktopLAN, route, id, keyText, hostKey, challenge)
	cancel()
	if err != nil {
		if errors.Is(err, peerclient.ErrHostIdentity) {
			writeError(w, 409, "host_identity_changed")
		} else {
			writeError(w, 502, "connection_failed")
		}
		return
	}
	if path == "descriptor" {
		writeJSON(w, 200, value)
		return
	}
	if profile != "lan" {
		writeError(w, 503, "identity_unavailable")
		return
	}
	client := peerclient.PinLAN(h.desktopLAN, certificate)
	defer client.CloseIdleConnections()

	var raw []byte
	if r.Method != http.MethodGet {
		var err error
		raw, err = body(w, r)
		if err != nil {
			writeError(w, 400, "invalid_request")
			return
		}
	}
	requestPath := "/sync/v1/" + path
	if r.URL.RawQuery != "" {
		requestPath += "?" + r.URL.RawQuery
	}
	key, err := h.desktopDeviceKey(profile)
	if err != nil {
		writeError(w, 503, "device_key_unavailable")
		return
	}
	public := key.Public().(ed25519.PublicKey)
	if path == "pair" {
		var pair map[string]any
		if r.Method != http.MethodPost || decode(raw, &pair) != nil || pair == nil {
			writeError(w, 400, "invalid_request")
			return
		}
		pair["publicKey"] = encoding.EncodeToString(public)
		raw, _ = json.Marshal(pair)
	}
	device := state.SyncDevice{ID: digest(public), Origin: desktopOrigin}
	if err := peerclient.Forward(w, r, client, route, requestPath, id, raw, device, key); err != nil {
		writeError(w, 502, "connection_failed")
	}
}

func validDesktopPath(method, path string) bool {
	if len(path) > 512 || strings.Contains(path, "//") {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || !safeToken(part) {
			return false
		}
	}
	root, _, _ := strings.Cut(path, "/")
	switch root {
	case "bot-avatars":
		return path == root && (method == http.MethodGet || method == http.MethodPost)
	case "lan-notifications":
		return method == http.MethodGet && path == root
	case "connection-requests", "routines":
		return method == http.MethodGet
	}
	return slices.Contains([]string{"descriptor", "pair", "shell", "search", "devices", "conversations", "subscriptions", "commands", "approvals", "files", "uploads", "handoffs", "migration-requests"}, root)
}
