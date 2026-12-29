package engine

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestAvatarSVGRendersOnlyStandaloneGeometry(t *testing.T) {
	clean, err := avatarSVG(`<svg role="img" xmlns:xlink="http://www.w3.org/1999/xlink"><defs><filter id="s"><feGaussianBlur stdDeviation="4"/></filter></defs><rect width="30" height="45" filter="url(#s)"/></svg>`)
	if err != nil || bytes.Contains(clean, []byte("filter")) || !bytes.Contains(clean, []byte("<rect")) {
		t.Fatalf("failed to strip optional filter: %s %v", clean, err)
	}
	raw, err := avatarSVG("Here is the result:\n" + `<svg width="9000" viewBox="0 0 512 512"><defs><linearGradient id="g"><stop stop-color="#fff"/></linearGradient></defs><circle fill="url(#g)" r="18"/></svg>`)
	if err != nil || !bytes.Contains(raw, []byte(`xmlns="http://www.w3.org/2000/svg" width="512" height="512"`)) || bytes.Contains(raw, []byte("9000")) {
		t.Fatalf("bad image: %s %v", raw, err)
	}
	for _, bad := range []string{
		"missing", "<svg></svg>", "<svg><script/></svg>", `<svg><path onclick="alert()"/></svg>`,
		`<svg><image href="file:///etc/hosts"/></svg>`, `<svg><path fill="url(https://example.com)"/></svg>`,
		`<svg><g style="color:red"/></svg>`, `<svg><path/></svg><svg><path/></svg>`,
		`<svg><path>` + strings.Repeat("x", 100<<10) + `</path></svg>`,
	} {
		if _, err := avatarSVG(bad); err == nil {
			t.Fatal("unsafe or invalid avatar accepted")
		}
	}
}

func TestAvatarRasterRequiresNativeResultAndCropsCenter(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 256, 128))
	for y := range 128 {
		for x := 64; x < 192; x++ {
			source.Set(x, y, color.White)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, source); err != nil {
		t.Fatal(err)
	}
	item := object{"result": base64.StdEncoding.EncodeToString(buf.Bytes()), "status": "failed"}
	var output avatarOutput
	output.codex(item)
	if _, err := output.raster("codex"); err == nil {
		t.Fatal("accepted failed generation")
	}
	item["status"] = "completed"
	output.codex(item)
	data, err := output.raster("codex")
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds() != image.Rect(0, 0, 512, 512) {
		t.Fatal("bad image", err)
	}
	if _, _, _, a := img.At(8, 8).RGBA(); a != 65535 {
		t.Fatal("kept a transparent edge instead of center crop")
	}
}

func TestQoderAvatarUsesAdvertisedStandardMode(t *testing.T) {
	created := object{"models": object{"availableModels": []any{
		object{"modelId": "local-inference", "name": "Custom"},
		object{"modelId": "session-standard", "name": "Mode \uff08Standard\uff09"},
	}}}
	if got := qoderAvatarModel(created); got != "session-standard" {
		t.Fatal(got)
	}
	if got := qoderAvatarModel(object{}); got != "" {
		t.Fatal(got)
	}
}
