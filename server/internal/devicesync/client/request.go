package client

import (
	"bytes"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"time"

	"yobo/server/internal/devicesync/internal/protocol"
	"yobo/server/internal/state"
)

func Forward(w http.ResponseWriter, r *http.Request, client *http.Client, route, target, id string, raw []byte, device state.SyncDevice, key ed25519.PrivateKey) error {
	request, err := http.NewRequestWithContext(r.Context(), r.Method, route+target, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	for _, name := range []string{"Content-Type", "Range", "If-Range"} {
		if value := r.Header.Get(name); value != "" {
			request.Header.Set(name, value)
		}
	}
	request = SignRequest(request, id, raw, device, key)
	// Generation can take minutes. Leave the shared LAN transport and its
	// short timeout untouched for all other requests.
	if request.Method == http.MethodPost && request.URL.Path == "/sync/v1/bot-avatars" {
		if transport, ok := client.Transport.(*http.Transport); ok {
			slow := transport.Clone()
			slow.ResponseHeaderTimeout = 5 * time.Minute
			defer slow.CloseIdleConnections()
			dedicated := *client
			dedicated.Transport = slow
			client = &dedicated
		}
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Range", "Content-Disposition", "Accept-Ranges", "ETag", "Retry-After"} {
		if value := response.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	if strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		controller := http.NewResponseController(w)
		_ = controller.Flush()
		_, _ = io.Copy(desktopStreamWriter{w, controller}, response.Body)
	} else {
		_, _ = io.Copy(w, response.Body)
	}
	return nil
}

func SignRequest(r *http.Request, id string, raw []byte, device state.SyncDevice, key ed25519.PrivateKey) *http.Request {
	if device.PeerGroup != "" {
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			conn, ok := info.Conn.(*tls.Conn)
			if !ok {
				return
			}
			state := conn.ConnectionState()
			binding, err := state.ExportKeyingMaterial(protocol.GroupRequestExporter, nil, 32)
			if err == nil {
				setDesktopProof(r, id, raw, device, key, binding)
			}
		}}
		return r.WithContext(httptrace.WithClientTrace(r.Context(), trace))
	}
	setDesktopProof(r, id, raw, device, key, nil)
	return r
}

func setDesktopProof(r *http.Request, id string, raw []byte, device state.SyncDevice, key ed25519.PrivateKey, binding []byte) {
	date, nonce := strconv.FormatInt(time.Now().Unix(), 10), state.ID()
	proof := strings.Join([]string{"yobo-sync/1", id, device.ID, device.Origin, r.Method, r.URL.RequestURI(), protocol.Digest(raw), date, nonce}, "\n")
	if device.PeerGroup != "" {
		proof += "\n" + device.PeerGroup + "\n" + device.ShareEpoch + "\n" + hex.EncodeToString(binding)
		r.Header.Set("X-Yobo-Group", device.PeerGroup)
		r.Header.Set("X-Yobo-Grant", device.ShareEpoch)
	}
	r.Header.Set("Origin", device.Origin)
	r.Header.Set("X-Yobo-Device", device.ID)
	r.Header.Set("X-Yobo-Time", date)
	r.Header.Set("X-Yobo-Nonce", nonce)
	r.Header.Set("X-Yobo-Proof", encoding.EncodeToString(ed25519.Sign(key, []byte(proof))))
}

type desktopStreamWriter struct {
	io.Writer
	controller *http.ResponseController
}

func (w desktopStreamWriter) Write(raw []byte) (int, error) {
	count, err := w.Writer.Write(raw)
	if err == nil {
		err = w.controller.Flush()
	}
	return count, err
}
