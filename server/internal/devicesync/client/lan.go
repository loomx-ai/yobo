package client

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

var encoding = base64.RawURLEncoding

type Descriptor struct {
	Migration     bool   `json:"migration,omitempty"`
	Protocol      int    `json:"protocol"`
	EnvironmentID string `json:"environmentId"`
	PublicKey     string `json:"publicKey"`
	Challenge     string `json:"challenge"`
	Signature     string `json:"signature"`
	TLSProof      string `json:"tlsProof,omitempty"`
}

const TLSExporter = "EXPORTER-Yobo-Host-Identity"

var ErrHostIdentity = errors.New("host identity changed")
var ErrHostCertificate = errors.New("host certificate changed")

func TLSIdentity(proof string, binding []byte) []byte {
	return []byte(proof + "\ntls\n" + hex.EncodeToString(binding))
}

func NewLAN(source func(net.IP) (net.IP, bool)) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	// The initial connection sends only a random challenge. The host signature
	// binds the TLS session to its device-sync key before any credentials are sent.
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}
	transport.ResponseHeaderTimeout = 12 * time.Second
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		dialer := net.Dialer{Timeout: 3 * time.Second}
		for _, address := range addresses {
			local, allowed := source(address.IP)
			if !allowed {
				continue
			}
			dialer.LocalAddr = nil
			if local != nil {
				dialer.LocalAddr = &net.TCPAddr{IP: local, Zone: address.Zone}
			}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(address.String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, errors.New("LAN host is unavailable")
	}
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("unexpected host redirect")
	}}
}

func VerifyLAN(ctx context.Context, client *http.Client, route, id, keyText string, hostKey ed25519.PublicKey, challenge string) (Descriptor, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, route+"/sync/v1/descriptor?challenge="+url.QueryEscape(challenge)+"&transport=tls", nil)
	if err != nil {
		return Descriptor{}, nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return Descriptor{}, nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Descriptor{}, nil, errors.New("host descriptor unavailable")
	}
	var value Descriptor
	if response.TLS == nil || len(response.TLS.PeerCertificates) == 0 ||
		json.NewDecoder(io.LimitReader(response.Body, 32<<10)).Decode(&value) != nil || value.Protocol != 1 ||
		value.EnvironmentID != id || value.PublicKey != keyText || value.Challenge != challenge {
		return Descriptor{}, nil, ErrHostIdentity
	}
	binding, bindingErr := response.TLS.ExportKeyingMaterial(TLSExporter, nil, 32)
	signature, signatureErr := encoding.DecodeString(value.TLSProof)
	proof := "yobo-sync/1\n" + id + "\n" + challenge
	if bindingErr != nil || signatureErr != nil || !ed25519.Verify(hostKey, TLSIdentity(proof, binding), signature) {
		return Descriptor{}, nil, ErrHostIdentity
	}
	return value, response.TLS.PeerCertificates[0].Raw, nil
}

func PinLAN(client *http.Client, certificate []byte) *http.Client {
	transport := client.Transport.(*http.Transport).Clone()
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	prior := transport.TLSClientConfig.VerifyConnection
	transport.TLSClientConfig.VerifyConnection = func(connection tls.ConnectionState) error {
		if len(connection.PeerCertificates) == 0 || !bytes.Equal(connection.PeerCertificates[0].Raw, certificate) {
			return ErrHostCertificate
		}
		if prior != nil {
			return prior(connection)
		}
		return nil
	}
	return &http.Client{Transport: transport, CheckRedirect: client.CheckRedirect}
}
