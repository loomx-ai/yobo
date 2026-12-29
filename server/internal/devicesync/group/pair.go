package group

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"

	"github.com/mendsec/cpace"

	"yobo/server/internal/devicesync/internal/protocol"
)

var ErrInvalidCode = errors.New("invalid_group_code")

type PairIdentity struct {
	Member      Member   `json:"member"`
	Group       string   `json:"group,omitempty"`
	Records     []Record `json:"records,omitempty"`
	HostProof   string   `json:"hostProof,omitempty"`
	ClientProof string   `json:"clientProof,omitempty"`
}

func (p PairIdentity) proof(id, role string) []byte {
	p.HostProof, p.ClientProof = "", ""
	value, _ := json.Marshal(p)
	return append([]byte("yobo-lan-pair/1\n"+id+"\n"+role+"\n"), value...)
}

func (p PairIdentity) Verified(id, role string) bool {
	hostProof, _ := encoding.DecodeString(p.HostProof)
	clientProof, _ := encoding.DecodeString(p.ClientProof)
	return p.Member.Valid() && (p.Group == "" || HexID(p.Group, 16)) &&
		ed25519.Verify(PublicKey(p.Member.HostKey), p.proof(id, role), hostProof) &&
		ed25519.Verify(PublicKey(p.Member.ClientKey), p.proof(id, role), clientProof)
}

func (p *PairIdentity) Sign(id, role string, host, client ed25519.PrivateKey) {
	proof := p.proof(id, role)
	p.HostProof = encoding.EncodeToString(ed25519.Sign(host, proof))
	p.ClientProof = encoding.EncodeToString(ed25519.Sign(client, proof))
}

func PairConfig(id, code string) cpace.Config {
	return cpace.Config{PRS: []byte(code), CI: []byte("Yobo LAN device group v1"), SID: []byte(id)}
}

func PairBinding(tlsState *tls.ConnectionState, id string) ([]byte, error) {
	if tlsState == nil {
		return nil, ErrInvalidCode
	}
	return tlsState.ExportKeyingMaterial("EXPORTER-Yobo-LAN-Pair-v1", []byte(id), 32)
}

func PairChannel(result cpace.Result, binding []byte) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, result.ISK, binding, "Yobo LAN pair messages v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func SealPair(channel cipher.AEAD, id, phase string, value any) []byte {
	raw, _ := json.Marshal(value)
	return channel.Seal(nil, nil, raw, []byte(id+"\n"+phase))
}

func OpenPair(channel cipher.AEAD, id, phase string, data []byte, value any) error {
	raw, err := channel.Open(nil, nil, data, []byte(id+"\n"+phase))
	if err != nil || protocol.Decode(raw, value) != nil {
		return ErrInvalidCode
	}
	return nil
}
