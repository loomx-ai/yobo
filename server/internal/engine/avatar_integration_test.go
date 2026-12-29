//go:build integration

package engine

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRealAvatar(t *testing.T) {
	name := os.Getenv("YOBO_TEST_ENGINE")
	if !Supported(name) {
		t.Skip("select a real avatar agent")
	}
	h := realHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	info, err := h.runtimes.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(name, info.Version)
	result, err := h.GenerateAvatar(ctx, AvatarRequest{Engine: name, Prompt: "An adorable little black cat with bright amber eyes and a curled tail against a warm peach background. Friendly flat illustration."})
	if err != nil {
		t.Fatal(err)
	}
	prefix, data, _ := strings.Cut(result.Image, ",")
	ext := "svg"
	if name == "codex" || name == "antigravity" {
		ext = "png"
	}
	if !strings.HasPrefix(prefix, "data:image/"+ext) {
		t.Fatal("wrong generation method", prefix)
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(raw) < 150 {
		t.Fatal("empty result", err)
	}
	t.Log(prefix, len(raw), "bytes")
	if dir := os.Getenv("YOBO_AVATAR_OUTPUT"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name+"."+ext), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
