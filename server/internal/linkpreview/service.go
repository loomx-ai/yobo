package linkpreview

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// Metadata contains page-authored text and an HTTPS icon URL, never executable HTML.
type Metadata struct {
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	IconURL     string `json:"iconUrl,omitempty"`
}

type previewCacheEntry struct {
	value   Metadata
	expires time.Time
}

// Some sites return a script-only compatibility page to non-browser user agents.
// Request their normal HTML document while still identifying this preview client.
const linkPreviewUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36 Yobo-LinkPreview/1.0"

type Service struct {
	client *http.Client
	mu     sync.Mutex
	cache  map[string]previewCacheEntry
	slots  chan struct{}
}

func previewURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || strings.Contains(u.Hostname(), "%") {
		return nil, errors.New("Invalid webpage URL.")
	}
	if port := u.Port(); port != "" && !((u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80")) {
		return nil, errors.New("Webpage previews support only standard HTTP and HTTPS ports.")
	}
	u.Fragment = ""
	return u, nil
}

var previewReservedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func publicPreviewIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, prefix := range previewReservedNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// Resolve once, validate every answer, then dial the validated IP itself. Redirects
// go through this same transport, preventing rebinding and access to local services.
func previewDialer(lookup func(context.Context, string, string) ([]netip.Addr, error), dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := lookup(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, errors.New("The webpage address could not be resolved.")
		}
		for _, ip := range ips {
			if !publicPreviewIP(ip) {
				return nil, errors.New("Local and private network addresses cannot be previewed.")
			}
		}
		for _, ip := range ips {
			var conn net.Conn
			conn, err = dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, err
	}
}

func New() *Service {
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		DialContext:         previewDialer(net.DefaultResolver.LookupNetIP, dialer.DialContext),
		TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 4 * time.Second,
		MaxResponseHeaderBytes: 32 << 10, MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second,
	}
	return &Service{
		client: &http.Client{Transport: transport, Timeout: 6 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("The webpage redirected too many times.")
			}
			_, err := previewURL(req.URL.String())
			return err
		}},
		cache: make(map[string]previewCacheEntry), slots: make(chan struct{}, 4),
	}
}

func (s *Service) Preview(ctx context.Context, address string) (Metadata, error) {
	u, err := previewURL(address)
	if err != nil {
		return Metadata{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	key := u.String()
	s.mu.Lock()
	cached, ok := s.cache[key]
	s.mu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return cached.value, nil
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return Metadata{URL: key}, nil
	}
	value, err := s.fetch(ctx, key)
	ttl := 10 * time.Minute
	if err != nil {
		value = Metadata{URL: key}
	}
	if err != nil || (value.Title == "" && value.Description == "" && value.IconURL == "") {
		ttl = time.Minute
	}
	s.mu.Lock()
	if len(s.cache) >= 256 {
		for old := range s.cache {
			delete(s.cache, old)
			break
		}
	}
	s.cache[key] = previewCacheEntry{value, time.Now().Add(ttl)}
	s.mu.Unlock()
	return value, nil
}

func (s *Service) fetch(ctx context.Context, address string) (Metadata, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return Metadata{}, err
	}
	req.Header.Set("User-Agent", linkPreviewUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	response, err := s.client.Do(req)
	if err != nil {
		return Metadata{}, err
	}
	defer response.Body.Close()
	media, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode != http.StatusOK || (media != "text/html" && media != "application/xhtml+xml") {
		return Metadata{}, errors.New("The webpage has no available HTML preview.")
	}
	reader, err := charset.NewReader(io.LimitReader(response.Body, 1<<20), response.Header.Get("Content-Type"))
	if err != nil {
		return Metadata{}, err
	}
	documentURL := req.URL
	if response.Request != nil {
		documentURL = response.Request.URL
	}
	preview := parseLinkPreviewAt(reader, documentURL)
	preview.URL = address
	return preview, nil
}

func previewText(value string, limit int) string {
	text := []rune(strings.Join(strings.Fields(value), " "))
	if len(text) > limit {
		return string(text[:limit]) + "…"
	}
	return string(text)
}

func parseLinkPreviewAt(reader io.Reader, documentURL *url.URL) Metadata {
	z := html.NewTokenizer(reader)
	z.SetMaxBuf(64 << 10)
	meta := make(map[string]string)
	var title strings.Builder
	inTitle := false
	var baseHref string
	type iconCandidate struct {
		href string
		rank int
	}
	var icons []iconCandidate
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		token := z.Token()
		if kind == html.StartTagToken || kind == html.SelfClosingTagToken {
			if token.Data == "body" {
				break
			}
			if token.Data == "title" {
				inTitle = true
			}
			if token.Data == "base" || token.Data == "link" {
				var href, rel string
				for _, attr := range token.Attr {
					if attr.Key == "href" {
						href = strings.TrimSpace(attr.Val)
					}
					if attr.Key == "rel" {
						rel = strings.ToLower(attr.Val)
					}
				}
				if token.Data == "base" && baseHref == "" {
					baseHref = href
				}
				if token.Data == "link" && href != "" {
					for _, relation := range strings.Fields(rel) {
						if relation == "icon" {
							icons = append(icons, iconCandidate{href, 2})
							break
						}
						if relation == "apple-touch-icon" {
							icons = append(icons, iconCandidate{href, 1})
						}
					}
				}
			}
			if token.Data == "meta" {
				var name, content string
				for _, attr := range token.Attr {
					if attr.Key == "name" || attr.Key == "property" {
						name = strings.ToLower(attr.Val)
					}
					if attr.Key == "content" {
						content = previewText(attr.Val, 320)
					}
				}
				if meta[name] == "" {
					meta[name] = content
				}
			}
		}
		if kind == html.EndTagToken {
			if token.Data == "head" {
				break
			}
			if token.Data == "title" {
				inTitle = false
			}
		}
		if kind == html.TextToken && inTitle && title.Len() < 2048 {
			title.WriteString(token.Data)
		}
	}
	first := func(values ...string) string {
		for _, value := range values {
			if value != "" {
				return value
			}
		}
		return ""
	}
	resolve := func(raw string, base *url.URL) string {
		if raw == "" {
			return ""
		}
		value, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		if base != nil {
			value = base.ResolveReference(value)
		}
		value, err = previewURL(value.String())
		if err != nil || value.Scheme != "https" {
			return ""
		}
		return value.String()
	}
	if base := resolve(baseHref, documentURL); base != "" {
		documentURL, _ = url.Parse(base)
	}
	var iconURL string
	rank := 0
	for _, icon := range icons {
		if resolved := resolve(icon.href, documentURL); resolved != "" && icon.rank > rank {
			iconURL, rank = resolved, icon.rank
		}
	}
	return Metadata{
		Title:       previewText(first(meta["og:title"], meta["twitter:title"], title.String()), 160),
		Description: first(meta["og:description"], meta["description"], meta["twitter:description"]),
		IconURL:     iconURL,
	}
}
