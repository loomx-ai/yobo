package eventactions

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEventReferencesHaveExactIdentity(t *testing.T) {
	r, ok := FindMR("\u8bf7\u8bc4\u5ba1\uff08https://github.com/ORG/Foo/pull/13/files\uff09\u3002\u91cd\u590d https://github.com/org/foo/pull/13")
	if !ok || r.URL() != "https://github.com/org/foo/pull/13" {
		t.Fatalf("MR = %+v, %v", r, ok)
	}
	for _, text := range []string{
		"https://github.com.attacker.test/org/foo/pull/13",
		"https://attacker@github.com/org/foo/pull/13",
		"https://github.com:443/org/foo/pull/13",
		"https://github.com/org/%2Ffoo/pull/13",
		"https://github.com/org/foo/pull/13 https://github.com/org/foo/pull/14",
	} {
		if r, ok := FindMR(text); ok {
			t.Errorf("accepted %q as %+v", text, r)
		}
	}
}

func fixtureCLI(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake CLI uses a POSIX shell")
	}
	file := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(file, []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestReviewPinsRevisionInReadOnlyCLIRequests(t *testing.T) {
	const base = "aabbccddeeff00112233445566778899aabbccdd"
	const head = "99887766554433221100ffeeddccbbaa99887766"
	t.Setenv("TEST_BASE", base)
	t.Setenv("TEST_HEAD", head)
	gh := fixtureCLI(t, `
test "$1 $2 $3 $4 $5" = 'api --hostname github.com --method GET'
case "$6" in
repos/acme/repo/pulls/17)
  printf '{"number":17,"html_url":"https://github.com/acme/repo/pull/17","base":{"sha":"%s"},"head":{"sha":"%s"}}' "$TEST_BASE" "$TEST_HEAD"
  ;;
--header)
  test "$7" = 'Accept: application/vnd.github.diff'
  test "$8" = "repos/acme/repo/compare/$TEST_BASE...$TEST_HEAD"
  printf 'diff --git a/x b/x\none pinned revision\n'
  ;;
*) exit 1;;
esac
`)
	c := CLI{GH: gh}
	ref := MRRef{Host: githubHost, Repo: "acme/repo", Number: 17}
	rev, err := c.ReviewHead(t.Context(), ref)
	if err != nil || rev.MR != ref || rev.HeadSHA != head || rev.BaseSHA != base {
		t.Fatalf("ReviewHead(%s) = %+v, %v", ref.URL(), rev, err)
	}
	diff, err := c.ReviewDiff(t.Context(), rev)
	if err != nil || !strings.Contains(diff, "one pinned revision") {
		t.Fatalf("ReviewDiff(%s) = %q, %v", ref.URL(), diff, err)
	}
}

func TestCLIResponseLimit(t *testing.T) {
	binary := fixtureCLI(t, "head -c 2000000 /dev/zero")
	if _, started, err := runCLI(context.Background(), binary, "test", nil); err == nil || !started {
		t.Fatalf("oversize CLI output: started=%v, err=%v", started, err)
	}
}
