//go:build integration

package linkpreview

import (
	"context"
	"os"
	"testing"
)

func TestLinkPreviewLive(t *testing.T) {
	if os.Getenv("YOBO_TEST_LINK_PREVIEW_NETWORK") != "1" {
		t.Skip("optional public-web smoke test")
	}
	s := New()
	for _, address := range []string{"https://www.baidu.com/", "https://www.aliyun.com/"} {
		t.Run(address, func(t *testing.T) {
			page, err := s.fetch(context.Background(), address)
			if err != nil {
				t.Fatal(err)
			}
			if page.Title == "" || page.Description == "" {
				t.Fatalf("missing page metadata: %+v", page)
			}
			if address == "https://www.baidu.com/" && page.Title != testChinese["Baidu title"] {
				t.Fatalf("unexpected Baidu title: %q", page.Title)
			}
			if address == "https://www.aliyun.com/" && page.IconURL == "" {
				t.Fatal("Aliyun declared icon missing")
			}
			t.Logf("%s: %s — %s (icon: %s)", page.URL, page.Title, page.Description, page.IconURL)
		})
	}
}
