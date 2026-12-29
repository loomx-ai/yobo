package dingtalk

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDingTalkImageDownloadDoesNotFollowUntrustedRedirect(t *testing.T) {
	client := NewClient()
	var seen int
	client.HTTP.Transport = testTransport(func(req *http.Request) (*http.Response, error) {
		seen++
		return &http.Response{
			StatusCode: http.StatusFound,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     http.Header{"Location": {"https://127.0.0.1/private"}},
		}, nil
	})
	_, _, err := client.DownloadAttachment(t.Context(), "", nil, Destination{}, Media{URL: "https://down.dingtalk.com/media/fixture", Type: "picture"}, 1<<20)
	if err == nil || seen != 1 {
		t.Fatalf("untrusted redirect was not refused: requests=%d err=%v", seen, err)
	}
}
