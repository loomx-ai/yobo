package devicesync

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zalando/go-keyring"

	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/app/connections"
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	peerclient "yobo/server/internal/devicesync/client"
	"yobo/server/internal/devicesync/internal/protocol"
	"yobo/server/internal/engine"
	"yobo/server/internal/platform"
	"yobo/server/internal/routines"
	"yobo/server/internal/secrets"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

const maxActiveFileTransfers = 4
const groupRequestExporter = protocol.GroupRequestExporter

type Host struct {
	lanCA            string
	lanBind          string
	lanServer        *http.Server
	lanAdvertisement *lanAdvertisement
	lanCertificate   atomic.Pointer[tls.Certificate]
	lanConnections   sync.Map
	LANURL           string
	DataDir          string
	context          context.Context
	store            *state.Store
	vault            secrets.Store
	exec             Execution
	Bots             *botconfig.Commands
	Connections      *connections.Service
	DingTalk         *dingtalkchannel.Service
	desktopLAN       *http.Client
	groupLAN         *http.Client
	groupPairLAN     *http.Client
	hostKeyMu        sync.Mutex
	desktopKeyMu     sync.Mutex
	desktopCacheMu   sync.Mutex
	migrationMu      sync.Mutex
	metrics          syncMetrics
	fileTransfers    chan struct{}
	downloadVersions downloadVersionCache
	group            groupHost
	groupClients     groupDesktopClients
	groupStreams     groupStreamHub
	mu               sync.Mutex
	pairing          map[string]time.Time
	nonces           map[string]time.Time
	subscriptions    map[string]subscription
	checkGeneration  uint64
	checkCode        string
	checkExpiry      time.Time
	checkedUntil     time.Time
}

type Execution interface {
	CaptureSyncLive([]string) (int64, []state.Run, map[string]chat.ReplyWindow, map[string][]chat.ProgressStep)
	SendSyncedMessage(string, chat.SendMessageInput, state.SyncTransaction, string, string, string) (state.Run, error)
	MarkSyncedMessagesRead(string, chat.MarkMessagesReadInput, state.SyncTransaction) error
	CancelSyncedRun(string, state.SyncTransaction) error
	StopConversation(string, state.StopConversationInput, *state.SyncTransaction) error
	ResolveSyncedApproval(string, string, string, connectors.ApprovalActor, state.SyncTransaction) error
	AnswerSyncedWork(string, work.Input, state.SyncTransaction) (state.Run, error)
	SelectSyncedQuestion(string, state.SyncTransaction) error
	ControlSyncedRoutine(string, routines.RoutineControlInput, state.SyncTransaction) (routines.RoutineCommandResult, error)
	PatchSyncedRoutine(string, *string, *string, state.SyncTransaction) error
	RuntimeInfos() []engine.RuntimeInfo
	Models(context.Context, string) ([]engine.ModelOption, error)
	PrepareHostHandover(bool) error
	HostHandover() bool
}

func New(ctx context.Context, store *state.Store, vault secrets.Store, exec Execution) *Host {
	h := &Host{context: ctx, store: store, vault: vault, desktopLAN: desktopLANClient, exec: exec,
		fileTransfers: make(chan struct{}, maxActiveFileTransfers), pairing: map[string]time.Time{},
		nonces: map[string]time.Time{}, subscriptions: map[string]subscription{}}
	h.groupPairLAN = peerclient.NewLAN(h.groupLANSource)
	h.groupLAN = peerclient.NewLAN(func(ip net.IP) (net.IP, bool) {
		// Paired devices can reconnect using the OS route, including VPNs.
		if ip.IsGlobalUnicast() || ip.IsLoopback() {
			return nil, true
		}
		return h.groupLANSource(ip)
	})
	return h
}

var encoding = base64.RawURLEncoding

func digest(raw []byte) string { return protocol.Digest(raw) }

func (h *Host) hostKey(id string, create bool) (ed25519.PrivateKey, error) {
	h.hostKeyMu.Lock()
	defer h.hostKeyMu.Unlock()
	name := "sync-host:" + id
	raw, err := h.vault.Get(name)
	if errors.Is(err, keyring.ErrNotFound) && create {
		_, key, err := ed25519.GenerateKey(nil)
		if err == nil {
			err = h.vault.Set(name, encoding.EncodeToString(key.Seed()))
		}
		return key, err
	}
	seed, decodeErr := encoding.DecodeString(raw)
	if err != nil || decodeErr != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("host_key_unavailable")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

type descriptor = peerclient.Descriptor

func (h *Host) descriptor(w http.ResponseWriter, r *http.Request) {
	challenge := r.URL.Query().Get("challenge")
	if len(challenge) < 24 || len(challenge) > 96 || !safeToken(challenge) {
		writeError(w, http.StatusBadRequest, "invalid_challenge")
		return
	}
	var identity state.SyncState
	if err := h.store.ReadSync(func(s state.SyncReader) error { identity = s.State.Sync; return nil }); err != nil {
		commandError(w, err)
		return
	}
	if !identity.Enabled && !identity.PeerEnabled && !(localPeerRequest(r) && r.URL.Query().Get("transport") == "tls" && identity.HostPublicKey != "") {
		writeError(w, http.StatusNotFound, "environment_unavailable")
		return
	}
	key, err := h.hostKey(identity.EnvironmentID, false)
	if err != nil || encoding.EncodeToString(key.Public().(ed25519.PublicKey)) != identity.HostPublicKey {
		writeError(w, http.StatusServiceUnavailable, "host_key_unavailable")
		return
	}
	proof := "yobo-sync/1\n" + identity.EnvironmentID + "\n" + challenge
	value := descriptor{Protocol: 1, Migration: true, EnvironmentID: identity.EnvironmentID, PublicKey: identity.HostPublicKey, Challenge: challenge,
		Signature: encoding.EncodeToString(ed25519.Sign(key, []byte(proof)))}
	if r.URL.Query().Get("transport") == "tls" && r.TLS != nil {
		binding, err := r.TLS.ExportKeyingMaterial(peerclient.TLSExporter, nil, 32)
		if err != nil {
			writeError(w, 503, "connection_failed")
			return
		}
		value.TLSProof = encoding.EncodeToString(ed25519.Sign(key, peerclient.TLSIdentity(proof, binding)))
	}
	writeJSON(w, 200, value)
}

func (h *Host) RemoteHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sync/v1/descriptor", h.descriptor)
	mux.HandleFunc("POST /sync/v1/pair", h.pair)
	mux.HandleFunc("POST /sync/v1/group/pake", h.acceptGroupPair)
	mux.HandleFunc("POST /sync/v1/group/records", h.exchangeGroup)
	mux.HandleFunc("POST /sync/v1/https-check", h.finishHostCheck)
	mux.HandleFunc("GET /sync/v1/shell", h.authorized(h.shell))
	mux.HandleFunc("GET /sync/v1/bot-avatars", h.authorized(h.botAvatars))
	mux.HandleFunc("POST /sync/v1/bot-avatars", h.authorized(h.botAvatars))
	mux.HandleFunc("GET /sync/v1/lan-notifications", h.authorized(h.lanNotifications))
	mux.HandleFunc("GET /sync/v1/search", h.authorized(h.search))
	mux.HandleFunc("GET /sync/v1/devices", h.authorized(h.remoteDevices))
	mux.HandleFunc("GET /sync/v1/conversations/{id}", h.authorized(h.detail))
	mux.HandleFunc("GET /sync/v1/conversations/{id}/models/{engine}", h.authorized(h.conversationModels))
	mux.HandleFunc("GET /sync/v1/conversations/{id}/notification-items/{item}", h.authorized(h.readNotificationItem))
	mux.HandleFunc("GET /sync/v1/conversations/{id}/history", h.authorized(h.history))
	mux.HandleFunc("GET /sync/v1/conversations/{id}/monitored-messages", h.authorized(h.monitoredMessages))
	mux.HandleFunc("GET /sync/v1/conversations/{id}/messages/{message}/text", h.authorized(h.messageText))
	mux.HandleFunc("POST /sync/v1/conversations/{id}/history-snapshots", h.authorized(h.createHistory))
	mux.HandleFunc("GET /sync/v1/conversations/{id}/history-snapshots/{snapshot}", h.authorized(h.readHistory))
	mux.HandleFunc("POST /sync/v1/conversations/{id}/history-snapshots/{snapshot}", h.authorized(h.readHistory))
	mux.HandleFunc("POST /sync/v1/subscriptions", h.authorized(h.subscribe))
	mux.HandleFunc("GET /sync/v1/subscriptions/{id}/events", h.authorized(h.events))
	mux.HandleFunc("POST /sync/v1/commands", h.authorized(h.command))
	mux.HandleFunc("/sync/v1/migration-requests/{id}", h.authorized(h.remoteMigrationRequest))
	mux.HandleFunc("POST /sync/v1/migration-transfer/{action}", h.authorized(h.receiveMigration))
	mux.HandleFunc("GET /sync/v1/conversations/{id}/migration-alias/{environment}/{original}/{message}", h.authorized(h.remoteMigrationAlias))
	mux.HandleFunc("GET /sync/v1/commands/{id}", h.authorized(h.receipt))
	mux.HandleFunc("GET /sync/v1/approvals/{id}", h.authorized(h.approvalPreview))
	mux.HandleFunc("GET /sync/v1/connection-requests/{id}", h.authorized(h.connectionOptions))
	mux.HandleFunc("GET /sync/v1/connection-requests/{id}/accounts/{account}/resources", h.authorized(h.connectionResources))
	mux.HandleFunc("GET /sync/v1/routines/{id}", h.authorized(h.routineConfig))
	mux.HandleFunc("GET /sync/v1/files/{id}/versions/{version}", h.authorizedFileTransfer(h.download))
	mux.HandleFunc("POST /sync/v1/uploads", h.authorizedFileTransfer(h.createUpload))
	mux.HandleFunc("PATCH /sync/v1/uploads/{id}", h.authorizedFileTransfer(h.uploadChunk))
	mux.HandleFunc("POST /sync/v1/uploads/{id}/complete", h.authorizedFileTransfer(h.completeUpload))
	mux.HandleFunc("GET /sync/v1/handoffs/{id}", h.authorized(h.readHandoff))
	mux.HandleFunc("GET /sync/v1/handoffs/{id}/workspaces", h.authorized(h.handoffWorkspaces))
	mux.HandleFunc("GET /sync/v1/references/{id}/history", h.readReference)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if origin := r.Header.Get("Origin"); validOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Yobo-Device, X-Yobo-Nonce, X-Yobo-Time, X-Yobo-Proof, Range, If-Range")
			w.Header().Set("Access-Control-Expose-Headers", "Content-Range, ETag, Retry-After")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func fileTransferBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	writeError(w, http.StatusTooManyRequests, errFileTransferBusy.Error())
}

var errFileTransferBusy = errors.New("file_transfer_busy")

func (h *Host) beginFileTransfer(w http.ResponseWriter) bool {
	select {
	case h.fileTransfers <- struct{}{}:
		return true
	default:
		fileTransferBusy(w)
		return false
	}
}

func (h *Host) endFileTransfer() {
	<-h.fileTransfers
}

func (h *Host) authorizedFileTransfer(next func(http.ResponseWriter, *http.Request, principal, []byte)) http.HandlerFunc {
	return h.authorized(func(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
		if !h.beginFileTransfer(w) {
			return
		}
		defer h.endFileTransfer()
		next(w, r, p, raw)
	})
}

func validOrigin(origin string) bool { return protocol.ValidOrigin(origin) }

func safeToken(id string) bool { return protocol.SafeToken(id) }

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func decode(raw []byte, value any) error {
	return protocol.Decode(raw, value)
}

func body(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	return io.ReadAll(http.MaxBytesReader(w, r.Body, 3<<20))
}

type principal struct {
	Device  state.SyncDevice
	Version uint64
	group   *groupHost
}

func (p principal) current(st *state.State) (state.SyncDevice, bool) {
	d, ok := st.Sync.Device(p.Device.ID)
	if d.PeerGroup != "" && (p.group == nil || !p.group.authorizes(d)) {
		return d, false
	}
	return d, ok && d.AuthorizationVersion == p.Version && d.ShareEpoch == p.Device.ShareEpoch && d.PublicKey == p.Device.PublicKey &&
		d.Subject == "" && d.Session == ""
}

func (h *Host) verifyProof(r *http.Request, raw []byte, device state.SyncDevice, environment string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" && r.TLS != nil {
		origin = "https://" + r.Host
	}
	nonce := r.Header.Get("X-Yobo-Nonce")
	date := r.Header.Get("X-Yobo-Time")
	unix, err := strconv.ParseInt(date, 10, 64)
	now := time.Now()
	if err != nil || time.Unix(unix, 0).Before(now.Add(-45*time.Second)) || time.Unix(unix, 0).After(now.Add(15*time.Second)) ||
		len(nonce) < 24 || len(nonce) > 96 || !safeToken(nonce) || device.Origin != origin {
		return false
	}
	key, _ := encoding.DecodeString(device.PublicKey)
	sig, _ := encoding.DecodeString(r.Header.Get("X-Yobo-Proof"))
	message := strings.Join([]string{"yobo-sync/1", environment, device.ID, origin, r.Method, r.URL.RequestURI(), digest(raw), date, nonce}, "\n")
	if device.PeerGroup != "" {
		if r.TLS == nil || r.Header.Get("X-Yobo-Group") != device.PeerGroup || r.Header.Get("X-Yobo-Grant") != device.ShareEpoch {
			return false
		}
		binding, err := r.TLS.ExportKeyingMaterial(groupRequestExporter, nil, 32)
		if err != nil {
			return false
		}
		message += "\n" + device.PeerGroup + "\n" + device.ShareEpoch + "\n" + hex.EncodeToString(binding)
	}
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, []byte(message), sig) {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for name, expiry := range h.nonces {
		if now.After(expiry) {
			delete(h.nonces, name)
		}
	}
	nonce = device.ID + "/" + nonce
	if _, ok := h.nonces[nonce]; ok || len(h.nonces) >= 8192 {
		return false
	}
	h.nonces[nonce] = time.Unix(unix, 0).Add(45 * time.Second)
	return true
}

func (h *Host) authorized(next func(http.ResponseWriter, *http.Request, principal, []byte)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && h.exec.HostHandover() {
			writeError(w, 503, "host_switching")
			return
		}
		raw, err := body(w, r)
		if err != nil {
			writeError(w, 400, "invalid_request")
			return
		}
		id := r.Header.Get("X-Yobo-Device")
		p := principal{group: &h.group}
		var environment, ownerSubject, ownerSession string
		var reapproval state.SyncReapprovalProof
		var awaitingReapproval, awaitingApproval bool
		if err := h.store.ReadSync(func(s state.SyncReader) error {
			var approved bool
			p.Device, approved = s.State.Sync.Device(id)
			if !approved {
				pending := p.Device
				p.Device = state.SyncDevice{}
				reapproval, awaitingReapproval = s.State.Sync.ReapprovalProof(id)
				if awaitingReapproval {
					p.Device = state.SyncDevice{ID: id, PublicKey: reapproval.PublicKey, Origin: reapproval.Origin,
						Subject: reapproval.Subject, Session: reapproval.Session}
				} else if r.URL.Path == "/sync/v1/shell" && s.State.Sync.Enabled && pending.Pending &&
					pending.ShareEpoch == s.State.Sync.ShareEpoch && (pending.Subject == "" || pending.Subject == s.State.Sync.OwnerSubject) {
					p.Device = pending
					awaitingApproval = true
				}
			}
			p.Version = p.Device.AuthorizationVersion
			environment = s.State.Sync.EnvironmentID
			ownerSubject, ownerSession = s.State.Sync.OwnerSubject, s.State.Sync.OwnerSession
			return nil
		}); err != nil {
			commandError(w, err)
			return
		}
		if p.Device.ID == "" || p.Device.PeerGroup != "" && !h.group.authorizes(p.Device) || !h.verifyProof(r, raw, p.Device, environment) {
			writeError(w, 403, "access_revoked")
			return
		}
		if r.Header.Get("Authorization") != "" || p.Device.Subject != "" || p.Device.Session != "" {
			writeError(w, 403, "access_revoked")
			return
		}
		if awaitingApproval {
			status, code := http.StatusForbidden, "access_revoked"
			if err := h.store.ReadSync(func(s state.SyncReader) error {
				sync := &s.State.Sync
				device := sync.Devices[id]
				if sync.Enabled && sync.EnvironmentID == environment && sync.OwnerSubject == ownerSubject && sync.OwnerSession == ownerSession &&
					device.ShareEpoch == sync.ShareEpoch && device.ShareEpoch == p.Device.ShareEpoch && device.PublicKey == p.Device.PublicKey &&
					device.Origin == p.Device.Origin && device.Subject == "" && device.Session == "" {
					if device.Pending {
						code = "device_approval_pending"
					} else {
						status, code = http.StatusServiceUnavailable, "device_approval_changed"
					}
				}
				return nil
			}); err != nil {
				commandError(w, err)
				return
			}
			writeError(w, status, code)
			return
		}
		if awaitingReapproval {
			// A grant or revocation can land while the device proof is being validated.
			status, code := http.StatusForbidden, "access_revoked"
			if err := h.store.ReadSync(func(s state.SyncReader) error {
				sync := &s.State.Sync
				if sync.EnvironmentID != environment || sync.OwnerSubject != ownerSubject || sync.OwnerSession != ownerSession {
					return nil
				}
				if current, ok := sync.ReapprovalProof(id); ok && current == reapproval {
					status, code = http.StatusConflict, "device_reapproval_required"
				} else if d, ok := sync.Device(id); ok && d.PublicKey == reapproval.PublicKey &&
					d.Origin == reapproval.Origin && d.Subject == reapproval.Subject && d.Session == reapproval.Session {
					status, code = http.StatusServiceUnavailable, "device_approval_changed"
				}
				return nil
			}); err != nil {
				commandError(w, err)
				return
			}
			writeError(w, status, code)
			return
		}
		next(w, r, p, raw)
	}
}

func (h *Host) Switching() bool { return h.exec.HostHandover() }

func workspaceTarget(st *state.State, c *chat.Conversation) (ref, label string) {
	if c.NeedsWorkdir {
		return "", ""
	}
	path := c.Workdir
	if path == "" {
		path = st.Settings.Workdir
	}
	return workspacePathTarget(st, path)
}

func workspacePathTarget(st *state.State, path string) (ref, label string) {
	real, err := workspace.Directory(path)
	if err != nil {
		return "", ""
	}
	device, inode, err := platform.DirectoryID(real)
	if err != nil {
		return "", ""
	}
	mac := hmac.New(sha256.New, []byte(st.Sync.WorkspaceKey))
	_, _ = io.WriteString(mac, real)
	_, _ = fmt.Fprintf(mac, "\n%d\n%d", device, inode)
	label = filepath.Base(real)
	if label == string(filepath.Separator) {
		label = ""
	}
	return encoding.EncodeToString(mac.Sum(nil)), label
}

func equalSecret(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func visible(d state.SyncDevice, o state.SyncObject) bool {
	return d.Has(o.BotID, state.SyncView) && d.Has(o.BotID, o.Permission)
}

func allowedBot(st *state.State, d state.SyncDevice, bot, permission string) bool {
	return st.AllowsBot(d, bot, permission)
}
