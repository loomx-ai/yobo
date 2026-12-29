package devicesync

import (
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"
)

func ValidLANURL(value string) bool {
	origin, err := url.Parse(value)
	return err == nil && origin.Scheme == "https" && validOrigin(value)
}

func ServeTLS(listener net.Listener, host *Host, certFile, keyFile string) (*http.Server, error) {
	if certFile == "" || keyFile == "" {
		return nil, errors.New("device sync requires a TLS certificate and key")
	}
	if _, err := tls.LoadX509KeyPair(certFile, keyFile); err != nil {
		return nil, err
	}
	server := &http.Server{Handler: host.lanHandler(), ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() {
		if err := server.ServeTLS(listener, certFile, keyFile); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("Device sync HTTPS stopped")
		}
	}()
	return server, nil
}

func (h *Host) lanHandler() http.Handler {
	remote := h.RemoteHandler()
	mux := http.NewServeMux()
	mux.HandleFunc("/sync/v1/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Yobo-Device") != "" {
			origin := r.Header.Get("Origin")
			if origin != groupOrigin && origin != desktopOrigin {
				writeError(w, http.StatusForbidden, "access_revoked")
				return
			}
		}
		remote.ServeHTTP(w, r)
	})
	return mux
}
