package group

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"

	"yobo/server/internal/devicesync/internal/protocol"
)

const MaxRecords = 512

var ErrRecords = errors.New("invalid_group_records")

type Member struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	HostKey   string `json:"publicKey"`
	ClientKey string `json:"clientKey"`
	Route     string `json:"route"`
}

func HexID(value string, size int) bool {
	if len(value) != size*2 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func PublicKey(value string) ed25519.PublicKey {
	key, err := encoding.DecodeString(value)
	if err != nil || len(key) != ed25519.PublicKeySize || encoding.EncodeToString(key) != value {
		return nil
	}
	return key
}

func (m Member) Valid() bool {
	return HexID(m.ID, 16) && PublicKey(m.HostKey) != nil && PublicKey(m.ClientKey) != nil &&
		m.HostKey != m.ClientKey && ValidName(m.Name) && Route(m.Route) == m.Route
}

func ValidName(name string) bool {
	return name == strings.TrimSpace(name) && name != "" && len(name) <= 80 && !strings.ContainsAny(name, "\x00\r\n")
}

func (m Member) SameIdentity(other Member) bool {
	return m.ID == other.ID && m.HostKey == other.HostKey && m.ClientKey == other.ClientKey
}

type Record struct {
	Group      string   `json:"group"`
	Kind       string   `json:"kind"`
	Signer     string   `json:"signer,omitempty"`
	Depends    []string `json:"depends,omitempty"`
	Member     *Member  `json:"member,omitempty"`
	Generation uint64   `json:"generation,omitempty"`
	Target     string   `json:"target,omitempty"`
	Signature  string   `json:"signature,omitempty"`
}

func (r Record) signedBytes() []byte {
	r.Signature = ""
	raw, _ := json.Marshal(r)
	return append([]byte("yobo-lan-group/1\n"), raw...)
}

func (r Record) ID() string {
	return protocol.Digest(append(r.signedBytes(), []byte(r.Signature)...))
}

func (r Record) Signed(key ed25519.PrivateKey) Record {
	r.Signature = encoding.EncodeToString(ed25519.Sign(key, r.signedBytes()))
	return r
}

type Ledger struct {
	ID      string
	Records []Record
	ByID    map[string]Record
	Past    map[string]map[string]bool
	Tips    []string
	Active  map[string]string
}

// Every operation proves the signer was a member in its causal past. A
// revocation permanently fences that generation, including concurrent grants.
func Verify(records []Record) (*Ledger, error) {
	if len(records) == 0 || len(records) > MaxRecords {
		return nil, ErrRecords
	}
	l := &Ledger{
		ID: records[0].Group, ByID: map[string]Record{}, Past: map[string]map[string]bool{},
	}
	if !HexID(l.ID, 16) {
		return nil, ErrRecords
	}
	pending := map[string]Record{}
	for _, r := range records {
		if r.Group != l.ID || r.Member != nil && !r.Member.Valid() || len(r.Depends) > MaxRecords ||
			!slices.IsSorted(r.Depends) {
			return nil, ErrRecords
		}
		pending[r.ID()] = r
	}
	tips := map[string]bool{}
	for len(pending) > 0 {
		progress := false
		for id, r := range pending {
			anc := map[string]bool{}
			ready := true
			for _, dependency := range r.Depends {
				past, ok := l.Past[dependency]
				if !ok {
					ready = false
					break
				}
				anc[dependency] = true
				for prior := range past {
					anc[prior] = true
				}
			}
			if !ready {
				continue
			}
			if !l.verifyRecord(r, anc) {
				return nil, ErrRecords
			}
			for _, dependency := range r.Depends {
				delete(tips, dependency)
			}
			tips[id] = true
			l.Records = append(l.Records, r)
			l.ByID[id], l.Past[id] = r, anc
			delete(pending, id)
			progress = true
		}
		if !progress {
			return nil, ErrRecords
		}
	}
	for tip := range tips {
		l.Tips = append(l.Tips, tip)
	}
	slices.Sort(l.Tips)
	l.Active = l.members(nil)
	return l, nil
}

func (l *Ledger) verifyRecord(r Record, past map[string]bool) bool {
	var signer *Member
	switch r.Kind {
	case "root":
		if len(l.Records) != 0 || len(past) != 0 || r.Signer != "" || r.Target != "" || r.Member == nil || r.Generation != 1 {
			return false
		}
		signer = r.Member
	case "join", "remove":
		grant := l.ByID[r.Signer]
		if !past[r.Signer] || grant.Member == nil {
			return false
		}
		signer = grant.Member
		active := l.members(past)
		if active[signer.ID] != r.Signer {
			return false
		}
		if r.Kind == "join" {
			if r.Member == nil || r.Target != "" || active[r.Member.ID] != "" ||
				r.Generation != l.generation(r.Member.ID, past)+1 {
				return false
			}
			for prior := range past {
				m := l.ByID[prior].Member
				if m != nil && (m.ID == r.Member.ID && !m.SameIdentity(*r.Member) ||
					m.ID != r.Member.ID && (m.HostKey == r.Member.HostKey || m.ClientKey == r.Member.ClientKey)) {
					return false
				}
			}
		} else {
			target := l.ByID[r.Target].Member
			if r.Member != nil || r.Generation != 0 || target == nil || active[target.ID] != r.Target {
				return false
			}
		}
	default:
		return false
	}
	signature, err := encoding.DecodeString(r.Signature)
	return err == nil && encoding.EncodeToString(signature) == r.Signature &&
		ed25519.Verify(PublicKey(signer.HostKey), r.signedBytes(), signature)
}

func (l *Ledger) generation(environment string, past map[string]bool) uint64 {
	var generation uint64
	for id, r := range l.ByID {
		if (past == nil || past[id]) && r.Member != nil && r.Member.ID == environment {
			generation = max(generation, r.Generation)
		}
	}
	return generation
}

func (l *Ledger) members(past map[string]bool) map[string]string {
	type generation struct {
		environment string
		number      uint64
	}
	revoked := map[generation][]string{}
	for id, r := range l.ByID {
		if r.Kind == "remove" && (past == nil || past[id]) {
			target := l.ByID[r.Target]
			key := generation{target.Member.ID, target.Generation}
			revoked[key] = append(revoked[key], id)
		}
	}
	valid := map[string]bool{}
	active := map[string]string{}
	for _, r := range l.Records {
		if r.Member == nil {
			continue
		}
		id := r.ID()
		if past != nil && !past[id] {
			continue
		}
		if r.Kind == "join" {
			source := l.ByID[r.Signer]
			if !valid[r.Signer] || slices.ContainsFunc(revoked[generation{source.Member.ID, source.Generation}], func(revocation string) bool {
				return !l.Past[revocation][id]
			}) {
				continue
			}
		}
		valid[id] = true
		if len(revoked[generation{r.Member.ID, r.Generation}]) != 0 {
			continue
		}
		current := l.ByID[active[r.Member.ID]]
		if r.Generation > current.Generation || r.Generation == current.Generation && id < current.ID() {
			active[r.Member.ID] = id
		}
	}
	return active
}

func (l *Ledger) Append(records ...Record) (*Ledger, error) {
	return Verify(append(slices.Clone(l.Records), records...))
}

func (l *Ledger) Add(signer string, member Member, key ed25519.PrivateKey) Record {
	return Record{Group: l.ID, Kind: "join", Signer: l.Active[signer], Depends: l.Tips,
		Member: &member, Generation: l.generation(member.ID, nil) + 1}.Signed(key)
}

func (l *Ledger) Remove(signer, target string, key ed25519.PrivateKey) Record {
	return Record{Group: l.ID, Kind: "remove", Signer: l.Active[signer], Depends: l.Tips, Target: l.Active[target]}.Signed(key)
}

func Route(value string) string {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "https://") {
		value = "https://" + value
	}
	if !protocol.ValidOrigin(value) {
		return ""
	}
	u, _ := url.Parse(value)
	host := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			return value
		}
		return ""
	}
	if strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".home.arpa") ||
		host != "" && !strings.Contains(host, ".") && protocol.SafeToken(host) {
		return value
	}
	return ""
}

var encoding = base64.RawURLEncoding
