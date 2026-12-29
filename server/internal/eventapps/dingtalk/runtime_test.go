package dingtalk

import (
	"os"
	"testing"
)

func TestInstallDWSRelease(t *testing.T) {
	if os.Getenv("YOBO_TEST_DWS_RELEASE") != "1" {
		t.Skip("Set YOBO_TEST_DWS_RELEASE=1 to download and verify the pinned DWS release.")
	}
	t.Setenv("DWS_CONFIG_DIR", t.TempDir())
	a := App{Dir: t.TempDir(), Path: func() string { return "" }}
	if a.binary() != "" {
		t.Fatal("expected an isolated device without DWS")
	}
	if err := a.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	path := a.binary()
	if got, ok := version(t.Context(), path); !ok || "v"+got != release {
		t.Fatalf("unexpected installed version %q", got)
	}
	if err := a.Prepare(t.Context()); err != nil || a.binary() != path {
		t.Fatalf("could not reuse the installed binary: %v", err)
	}
}
