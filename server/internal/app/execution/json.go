package execution

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

type object = map[string]any

func decode(raw json.RawMessage) object { v := object{}; _ = json.Unmarshal(raw, &v); return v }
func str(m object, k string) string     { v, _ := m[k].(string); return v }
func obj(m object, k string) object     { v, _ := m[k].(map[string]any); return v }

func marshal(v any) string { b, _ := json.Marshal(v); return string(b) }

func hash(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }
