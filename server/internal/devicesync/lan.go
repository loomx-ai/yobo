package devicesync

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/zalando/go-keyring"

	peerclient "yobo/server/internal/devicesync/client"
	"yobo/server/internal/state"
)

type lanConfig struct {
	Address string `json:"address"`
	Name    string `json:"name"`
	Port    int    `json:"port"`
	adapter string
}

type lanAdvertisement struct {
	name   string
	bind   string
	stop   context.CancelFunc
	closed chan struct{}
}

func defaultLANName(environment string) string {
	return "yobo-" + environment[:12] + ".local"
}

func startLANAdvertisement(ctx context.Context, name, bind string, port int, address string) (*lanAdvertisement, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, "/usr/bin/dns-sd", "-P", strings.TrimSuffix(name, ".local"), "_yobo._tcp", "local.", strconv.Itoa(port), name+".", address)
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	advertisement := &lanAdvertisement{name: name, bind: bind, stop: cancel, closed: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(advertisement.closed)
	}()
	return advertisement, nil
}

func lanAddresses(addresses []net.Addr) []string {
	ipv4 := []string{}
	var ipv6 []string
	for _, address := range addresses {
		ip, _, err := net.ParseCIDR(address.String())
		if err != nil {
			continue
		}
		if ip.To4() != nil {
			if ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				ipv4 = append(ipv4, ip.String())
			}
		} else if ip.IsGlobalUnicast() || ip.IsLoopback() {
			ipv6 = append(ipv6, ip.String())
		}
	}
	return append(ipv4, ipv6...)
}

func lanAdapter(adapter net.Interface) bool {
	return adapter.Flags&net.FlagUp != 0 && adapter.Flags&net.FlagPointToPoint == 0 &&
		(adapter.Flags&net.FlagMulticast != 0 || adapter.Flags&net.FlagLoopback != 0)
}

func localLANNetworks() []net.Addr {
	interfaces, _ := net.Interfaces()
	var networks []net.Addr
	for _, adapter := range interfaces {
		if lanAdapter(adapter) {
			addresses, _ := adapter.Addrs()
			networks = append(networks, addresses...)
		}
	}
	return networks
}

func lanSource(networks []net.Addr, bound, peer net.IP) net.IP {
	if !peer.IsGlobalUnicast() && !peer.IsLoopback() && !peer.IsLinkLocalUnicast() {
		return nil
	}
	for _, address := range networks {
		network, ok := address.(*net.IPNet)
		if ok && (bound == nil || bound.Equal(network.IP)) && network.IP.IsLoopback() == peer.IsLoopback() && network.Contains(peer) {
			return network.IP
		}
	}
	return nil
}

func (h *Host) groupLANSource(peer net.IP) (net.IP, bool) {
	h.mu.Lock()
	bind := h.lanBind
	h.mu.Unlock()
	host, _, _ := net.SplitHostPort(bind)
	source := lanSource(localLANNetworks(), net.ParseIP(host), peer)
	return source, source != nil
}

func (h *Host) localLAN(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		raw, err := body(w, r)
		var config lanConfig
		if err != nil || decode(raw, &config) != nil {
			writeError(w, 400, "invalid_lan_configuration")
			return
		}
		if err := h.configureLAN(config); err != nil {
			writeError(w, 400, "lan_https_unavailable")
			return
		}
	}
	h.mu.Lock()
	url, certificate := h.LANURL, h.lanCA
	h.mu.Unlock()
	var configured lanConfig
	var suggestedName string
	_ = h.store.ReadSync(func(r state.SyncReader) error {
		s := r.State.Sync
		configured = lanConfig{Address: s.LANAddress, Name: s.LANName, Port: s.LANPort}
		if runtime.GOOS == "darwin" {
			suggestedName = defaultLANName(s.EnvironmentID)
		}
		return nil
	})
	fingerprint := ""
	if root, _ := pem.Decode([]byte(certificate)); root != nil {
		fingerprint = digest(root.Bytes)
	}
	writeJSON(w, 200, map[string]any{"addresses": lanAddresses(localLANNetworks()), "url": url, "certificate": certificate,
		"fingerprint": fingerprint, "canConfigure": true, "configured": configured, "suggestedName": suggestedName})
}

func randomSerial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
}

func (h *Host) lanRoot(environment string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	keyName := "sync-lan-root:" + environment
	raw, err := h.vault.Get(keyName)
	if err == nil {
		encoded, rest, ok := strings.Cut(raw, ".")
		private, keyErr := encoding.DecodeString(encoded)
		cert, certErr := encoding.DecodeString(rest)
		if !ok || keyErr != nil || certErr != nil {
			return nil, nil, errors.New("invalid_ca")
		}
		key, err := x509.ParseECPrivateKey(private)
		if err != nil {
			return nil, nil, err
		}
		root, err := x509.ParseCertificate(cert)
		return root, key, err
	}
	if !errors.Is(err, keyring.ErrNotFound) {
		return nil, nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Yobo LAN " + environment[:8]},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(5, 0, 0), BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	private, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	if err := h.vault.Set(keyName, encoding.EncodeToString(private)+"."+encoding.EncodeToString(der)); err != nil {
		return nil, nil, err
	}
	root, err := x509.ParseCertificate(der)
	return root, key, err
}

func (h *Host) configureLAN(config lanConfig) error {
	address := net.ParseIP(config.Address)
	if address == nil || lanSource(localLANNetworks(), address, address) == nil || config.Port < 1024 || config.Port > 65535 {
		return errors.New("invalid_lan_address")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var environment string
	_ = h.store.ReadSync(func(r state.SyncReader) error { environment = r.State.Sync.EnvironmentID; return nil })
	name := config.Name
	advertise := runtime.GOOS == "darwin" && !address.IsLoopback()
	if advertise && name == "" {
		name = defaultLANName(environment)
	} else if name == "" {
		name = address.String()
	}
	authority := net.JoinHostPort(name, strconv.Itoa(config.Port))
	if !ValidLANURL("https://"+authority) || strings.ContainsAny(name, "%/\\") || net.ParseIP(name) == nil &&
		(strings.Contains(name, ":") || strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-.") != "") {
		return errors.New("invalid_lan_name")
	}
	root, key, err := h.lanRoot(environment)
	if err != nil {
		return err
	}
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	serial, err := randomSerial()
	if err != nil {
		return err
	}
	cert := &x509.Certificate{SerialNumber: serial, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(0, 2, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(name); ip != nil {
		cert.IPAddresses = []net.IP{ip}
	} else {
		cert.DNSNames = []string{name}
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, root, &private.PublicKey, key)
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: name}); err != nil {
		return err
	}
	certificate := tls.Certificate{Certificate: [][]byte{der, root.Raw}, PrivateKey: private, Leaf: leaf}
	bind := net.JoinHostPort(config.Address, strconv.Itoa(config.Port))
	var listener net.Listener
	if h.lanServer == nil || h.lanBind != bind {
		listener, err = net.Listen("tcp", bind)
		if err != nil && config.adapter != "" {
			listener, err = net.Listen("tcp", net.JoinHostPort(config.Address, "0"))
			if err == nil {
				config.Port = listener.Addr().(*net.TCPAddr).Port
				bind = listener.Addr().String()
				authority = net.JoinHostPort(name, strconv.Itoa(config.Port))
			}
		}
		if err != nil {
			return err
		}
	}
	advertisement := h.lanAdvertisement
	serviceName := defaultLANName(environment)
	if advertise && (advertisement == nil || advertisement.bind != bind || advertisement.name != serviceName || advertisement.exited()) {
		advertisement, err = startLANAdvertisement(h.context, serviceName, bind, config.Port, config.Address)
		if err != nil {
			if listener != nil {
				_ = listener.Close()
			}
			return err
		}
	} else if !advertise {
		advertisement = nil
	}
	err = h.store.Update("sync.lan.configured", "", "", func(st *state.State) error {
		st.Sync.LANAddress, st.Sync.LANName, st.Sync.LANPort, st.Sync.LANInterface = config.Address, config.Name, config.Port, config.adapter
		return nil
	})
	if err != nil {
		if listener != nil {
			_ = listener.Close()
		}
		if advertisement != nil && advertisement != h.lanAdvertisement {
			advertisement.stop()
		}
		return err
	}
	if h.lanAdvertisement != nil && h.lanAdvertisement != advertisement {
		h.lanAdvertisement.stop()
	}
	h.lanAdvertisement = advertisement
	h.lanCertificate.Store(&certificate)
	if listener == nil {
		// A new check must use the replacement certificate after renewal.
		h.lanConnections.Range(func(conn, _ any) bool {
			_ = conn.(net.Conn).Close()
			return true
		})
	} else {
		if h.lanServer != nil {
			_ = h.lanServer.Close()
		}
		server := &http.Server{Handler: h.lanHandler(), ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10, ConnState: h.trackLANConnection, TLSConfig: &tls.Config{
				MinVersion: tls.VersionTLS12, SessionTicketsDisabled: true, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
					return h.lanCertificate.Load(), nil
				},
			}}
		h.lanServer, h.lanBind = server, bind
		go func() { _ = server.ServeTLS(listener, "", "") }()
	}
	h.LANURL, h.lanCA = "https://"+authority, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Raw}))
	h.checkCode, h.checkExpiry, h.checkedUntil = "", time.Time{}, time.Time{}
	clear(h.pairing)
	return nil
}

func (h *Host) trackLANConnection(conn net.Conn, phase http.ConnState) {
	if secured, ok := conn.(*tls.Conn); ok {
		conn = secured.NetConn()
	}
	switch phase {
	case http.StateNew:
		h.lanConnections.Store(conn, struct{}{})
	case http.StateClosed, http.StateHijacked:
		h.lanConnections.Delete(conn)
	}
}

func checkLANHTTPS(ctx context.Context, route, ca, environment, publicKey string) string {
	key, err := encoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return "lan_host_identity_unavailable"
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if ca != "" {
		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM([]byte(ca)) {
			return "lan_certificate_untrusted"
		}
	}
	transport := &http.Transport{TLSClientConfig: tlsConfig}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	_, _, err = peerclient.VerifyLAN(ctx, client, route, environment, publicKey, key, state.ID())
	if err == nil {
		return ""
	}
	var dns *net.DNSError
	var name x509.HostnameError
	var invalid x509.CertificateInvalidError
	var unknown x509.UnknownAuthorityError
	switch {
	case errors.As(err, &dns):
		return "lan_name_unresolved"
	case errors.As(err, &name):
		return "lan_certificate_name_mismatch"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "lan_certificate_invalid_dates"
	case errors.As(err, &unknown), errors.As(err, &invalid):
		return "lan_certificate_untrusted"
	case errors.Is(err, peerclient.ErrHostIdentity):
		return "lan_host_identity_unavailable"
	default:
		return "lan_https_unavailable"
	}
}

func (a *lanAdvertisement) exited() bool {
	select {
	case <-a.closed:
		return true
	default:
		return false
	}
}

func (h *Host) StartLAN() error {
	config := h.savedLAN()
	if config.Address == "" {
		return nil
	}
	if config.adapter != "" {
		config.Address = networkAddress(config.adapter)
	}
	if err := h.configureLAN(config); err != nil {
		return h.ensureGroupLAN()
	}
	return nil
}

func (h *Host) savedLAN() lanConfig {
	var config lanConfig
	_ = h.store.ReadSync(func(s state.SyncReader) error {
		c := s.State.Sync
		config = lanConfig{Address: c.LANAddress, Name: c.LANName, Port: c.LANPort, adapter: c.LANInterface}
		return nil
	})
	return config
}

func (h *Host) SetLANURL(route string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.LANURL = route
}

func (h *Host) ensureGroupLAN() error {
	h.mu.Lock()
	haveListener := h.LANURL != ""
	h.mu.Unlock()
	if haveListener {
		return nil
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return err
	}
	for _, adapter := range interfaces {
		if address := networkAddress(adapter.Name); address != "" {
			return h.configureLAN(lanConfig{Address: address, Port: 8443, adapter: adapter.Name})
		}
	}
	return errors.New("lan_https_unavailable")
}

func networkAddress(name string) string {
	adapter, err := net.InterfaceByName(name)
	if err != nil || !lanAdapter(*adapter) {
		return ""
	}
	addresses, _ := adapter.Addrs()
	for _, address := range lanAddresses(addresses) {
		ip := net.ParseIP(address)
		if !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			return address
		}
	}
	return ""
}

func (h *Host) refreshGroupLAN() {
	h.mu.Lock()
	configured := h.LANURL != ""
	h.mu.Unlock()
	config := h.savedLAN()
	if config.adapter == "" {
		return
	}
	if address := networkAddress(config.adapter); address != "" && (!configured || address != config.Address) {
		config.Address = address
		_ = h.configureLAN(config)
	}
}

func (h *Host) StopLAN() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.lanServer != nil {
		_ = h.lanServer.Close()
	}
	if h.lanAdvertisement != nil {
		h.lanAdvertisement.stop()
	}
}
