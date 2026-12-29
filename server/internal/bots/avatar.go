package bots

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"

	"golang.org/x/image/webp"
)

// Avatars travel with Bot identity in snapshots and device sync. Keep only the
// bounded, square, static WebP, never the source file or the Agent's SVG.
func ValidateAvatar(value string) error {
	if value == "" {
		return nil
	}
	const limit = 40 << 10
	invalid := errors.New("Invalid Bot avatar.")
	encoded, ok := strings.CutPrefix(value, "data:image/webp;base64,")
	if !ok || len(encoded) > base64.StdEncoding.EncodedLen(limit) {
		return invalid
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(raw) < 20 || len(raw) > limit || int(binary.LittleEndian.Uint32(raw[4:])) != len(raw)-8 || base64.StdEncoding.EncodeToString(raw) != encoded {
		return invalid
	}
	for i := 12; i < len(raw); {
		if len(raw)-i < 8 {
			return invalid
		}
		switch string(raw[i : i+4]) {
		case "VP8X", "VP8 ", "VP8L", "ALPH", "ICCP":
		default:
			return invalid
		}
		n := int(binary.LittleEndian.Uint32(raw[i+4:]))
		if n > len(raw)-i-8 {
			return invalid
		}
		i += 8 + n + n%2
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != 512 || cfg.Height != 512 {
		return invalid
	}
	img, err := webp.Decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Dx() != 512 || img.Bounds().Dy() != 512 {
		return invalid
	}
	return nil
}
