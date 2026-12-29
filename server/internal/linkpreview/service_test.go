package linkpreview

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

//go:embed testdata/chinese.json
var chineseFixture []byte

var testChinese = func() map[string]string {
	var data map[string]string
	if err := json.Unmarshal(chineseFixture, &data); err != nil {
		panic(err)
	}
	return data
}()

func TestLinkPreviewMetadata(t *testing.T) {
	page := parseLinkPreviewAt(strings.NewReader(testChinese["Open Graph document"]), nil)
	if page.Title != testChinese["Open Graph title"] || page.Description != testChinese["Open Graph description"] {
		t.Fatalf("%+v", page)
	}
	page = parseLinkPreviewAt(strings.NewReader(testChinese["HTML metadata document"]), nil)
	if page.Title != testChinese["HTML title"] || page.Description != testChinese["HTML description"] {
		t.Fatalf("%+v", page)
	}
	page = parseLinkPreviewAt(strings.NewReader(`<meta name="description" content="`+strings.Repeat(testChinese["truncation character"], 400)+`">`), nil)
	if len([]rune(page.Description)) != 321 {
		t.Fatal("description is not bounded")
	}
	page = parseLinkPreviewAt(strings.NewReader(`<script>const x = '<meta name="description" content="script">';</script><title>Safe</title>`), nil)
	if page.Description != "" || page.Title != "Safe" {
		t.Fatalf("script was parsed as metadata: %+v", page)
	}
}

func TestLinkPreviewDeclaredIcons(t *testing.T) {
	base, _ := url.Parse("https://www.example.com/docs/page")
	for _, tc := range []struct{ name, html, want string }{
		{"CDN", `<link rel="icon" href="https://cdn.example.com/brand.ico">`, "https://cdn.example.com/brand.ico"},
		{"relative", `<link rel="shortcut icon" href="../brand.png">`, "https://www.example.com/brand.png"},
		{"protocol relative", `<link rel="ICON" href="//cdn.example.com/logo.svg">`, "https://cdn.example.com/logo.svg"},
		{"document base", `<base href="https://cdn.example.com/assets/"><link rel="icon" href="brand.png">`, "https://cdn.example.com/assets/brand.png"},
		{"prefer favicon", `<link rel="apple-touch-icon" href="/touch.png"><link rel="icon" href="/favicon.png">`, "https://www.example.com/favicon.png"},
		{"reject unsafe", `<link rel="icon" href="javascript:alert(1)"><link rel="icon" href="data:image/svg+xml,x"><link rel="icon" href="https://user:password@cdn.example.com/x"><link rel="icon" href="http://cdn.example.com/x"><link rel="apple-touch-icon" href="/safe.png">`, "https://www.example.com/safe.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if page := parseLinkPreviewAt(strings.NewReader(tc.html), base); page.IconURL != tc.want {
				t.Fatalf("got %q, want %q", page.IconURL, tc.want)
			}
		})
	}
	s := New()
	s.client.Transport = previewRoundTrip(func(r *http.Request) (*http.Response, error) {
		final, _ := http.NewRequest("GET", "https://www.example.com/landing/page", nil)
		return &http.Response{StatusCode: 200, Request: final, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(`<link rel="icon" href="brand.ico">`))}, nil
	})
	page, err := s.fetch(context.Background(), "https://example.com/")
	if err != nil || page.IconURL != "https://www.example.com/landing/brand.ico" {
		t.Fatalf("icon did not use final document URL: %+v, %v", page, err)
	}
}

func TestLinkPreviewRejectsUnsafeURLsAndIPs(t *testing.T) {
	for _, address := range []string{"file:///etc/passwd", "javascript:alert(1)", "ftp://example.com", "https://user:password@example.com", "https://example.com:9000/", "http://[fe80::1%25en0]/"} {
		if _, err := previewURL(address); err == nil {
			t.Errorf("accepted %s", address)
		}
	}
	for _, address := range []string{"127.0.0.1", "10.1.2.3", "169.254.169.254", "172.16.0.1", "192.168.1.1", "100.100.100.200", "0.0.0.0", "224.0.0.1", "::1", "::ffff:127.0.0.1", "fc00::1", "fe80::1", "64:ff9b::7f00:1", "2002:7f00:1::"} {
		if publicPreviewIP(netip.MustParseAddr(address)) {
			t.Errorf("accepted %s", address)
		}
	}
	for _, address := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !publicPreviewIP(netip.MustParseAddr(address)) {
			t.Errorf("rejected public %s", address)
		}
	}
}

func TestLinkPreviewDialPinsValidatedDNSAnswers(t *testing.T) {
	answers := []netip.Addr{netip.MustParseAddr("8.8.8.8")}
	var target string
	dial := previewDialer(func(context.Context, string, string) ([]netip.Addr, error) { return answers, nil }, func(_ context.Context, _, address string) (net.Conn, error) {
		target = address
		return nil, errors.New("test dial")
	})
	_, _ = dial(context.Background(), "tcp", "example.com:443")
	if target != "8.8.8.8:443" {
		t.Fatalf("hostname re-resolved during dial: %s", target)
	}
	target = ""
	answers = append(answers, netip.MustParseAddr("127.0.0.1"))
	if _, err := dial(context.Background(), "tcp", "example.com:443"); err == nil || target != "" {
		t.Fatal("mixed private/public DNS results were dialed")
	}
	client := New().client
	req, _ := http.NewRequest("GET", "file:///tmp/test", nil)
	if client.CheckRedirect(req, nil) == nil {
		t.Fatal("unsafe redirect accepted")
	}
	req, _ = http.NewRequest("GET", "https://example.com", nil)
	if client.CheckRedirect(req, []*http.Request{req, req, req}) == nil {
		t.Fatal("redirect limit missing")
	}
}

type previewRoundTrip func(*http.Request) (*http.Response, error)

func (f previewRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLinkPreviewFetchCacheAndFallback(t *testing.T) {
	s := New()
	calls := 0
	s.client.Transport = previewRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("local credentials forwarded")
		}
		if r.URL.Path == "/unavailable" {
			return nil, errors.New("offline")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(`<title>Example</title><meta name="description" content="Page description">`))}, nil
	})
	call := func(path string) Metadata {
		t.Helper()
		value, err := s.Preview(context.Background(), "https://example.com/"+path)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	for i := 0; i < 2; i++ {
		if value := call("page#section"); value.Title != "Example" || value.Description != "Page description" || value.URL != "https://example.com/page" {
			t.Fatalf("%+v", value)
		}
	}
	if calls != 1 {
		t.Fatal("preview was not cached")
	}
	if value := call("unavailable"); value.Title != "" || value.Description != "" {
		t.Fatal("network failure invented metadata")
	}
	call("unavailable")
	if calls != 2 {
		t.Fatal("failed preview was not cached briefly")
	}
	s.client.Transport = previewRoundTrip(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := s.fetch(ctx, "https://example.com/slow"); err == nil {
		t.Fatal("cancelled preview succeeded")
	}
}

func TestLinkPreviewBrowserCompatibleDocument(t *testing.T) {
	s := New()
	s.client.Transport = previewRoundTrip(func(r *http.Request) (*http.Response, error) {
		// Reproduce the two document variants returned by the same Baidu URL.
		body := `<html><head><script>location.replace(location.href.replace("https://","http://"))</script></head></html>`
		if strings.Contains(r.UserAgent(), "Mozilla/5.0") && strings.Contains(r.UserAgent(), "AppleWebKit/") {
			body = testChinese["Baidu document"]
		}
		if !strings.Contains(r.UserAgent(), "Yobo-LinkPreview/") {
			t.Fatal("preview request no longer identifies Yobo")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	page, err := s.fetch(context.Background(), "https://www.baidu.com/")
	if err != nil || page.Title != testChinese["Baidu title"] || page.Description != testChinese["Baidu description"] {
		t.Fatalf("normal document metadata missing: %+v, %v", page, err)
	}

	s.client.Transport = previewRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(`<html><head></head></html>`))}, nil
	})
	_, err = s.Preview(context.Background(), "https://example.com/")
	if err != nil || time.Until(s.cache["https://example.com/"].expires) > time.Minute {
		t.Fatal("empty successful response was cached as a complete preview")
	}
}
