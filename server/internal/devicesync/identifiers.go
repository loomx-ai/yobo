package devicesync

import (
	"crypto/ed25519"

	"yobo/server/internal/devicesync/group"
)

func isHexID(value string, size int) bool      { return group.HexID(value, size) }
func publicKey(value string) ed25519.PublicKey { return group.PublicKey(value) }
