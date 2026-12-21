package mesh

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"time"
)

// The client side of alcove-signal/1, the opt-in Cloudflare service that
// only exchanges addresses so two devices can punch a UDP hole to each
// other (services/signal/PROTOCOL.md; docs/mesh-nat-traversal.md §8.0).
// This file holds the derivations, the sealed candidate lists and the wire
// messages; signal_client.go talks to the service and punch.go does the UDP
// and QUIC part.

// DefaultSignalURL is the project's signaling service. Users may point the
// setting at their own deployment of services/signal.
const DefaultSignalURL = "wss://signal.precinct.cloud"

// DefaultSTUNServer is Cloudflare's public STUN service; the signaling
// service runs on Cloudflare too, so it adds no third party
// (PROTOCOL.md §7).
const DefaultSTUNServer = "stun.cloudflare.com:3478"

const (
	signalVersion      = 1
	signalMaxAddrs     = 8
	signalMaxSealed    = 8 * 1024
	signalClockSkew    = 120 * time.Second
	signalSIDSize      = 16
	signalPhoneTimeout = 15 * time.Second
)

// signalLabel is L(name): "alcove-signal/1 " + name + 0x00.
func signalLabel(name string) []byte {
	return append([]byte("alcove-signal/1 "+name), 0)
}

func sha256Of(parts ...[]byte) []byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// signalKeys are what a device derives from the desktop's identity key.
// Every paired device knows pub and so rid, authKey and sealKey; only the
// desktop holds the seed and so the signing key (PROTOCOL.md §2).
type signalKeys struct {
	rid     string
	authKey []byte
	sealKey []byte
	// sign is nil unless derived from the desktop's own private key.
	sign ed25519.PrivateKey
}

func deriveSignalKeys(pub ed25519.PublicKey) signalKeys {
	return signalKeys{
		rid:     hex.EncodeToString(sha256Of(signalLabel("rid"), pub)),
		authKey: sha256Of(signalLabel("auth"), pub),
		sealKey: sha256Of(signalLabel("seal"), pub),
	}
}

// deriveDesktopSignalKeys adds the signing key, whose seed is
// SHA256(L("sign") ‖ identity seed).
func deriveDesktopSignalKeys(priv ed25519.PrivateKey) signalKeys {
	k := deriveSignalKeys(priv.Public().(ed25519.PublicKey))
	k.sign = ed25519.NewKeyFromSeed(sha256Of(signalLabel("sign"), priv.Seed()))
	return k
}

// registerSig signs L("register") ‖ nonce ‖ rid ‖ authKey.
func (k signalKeys) registerSig(nonce []byte) []byte {
	msg := append(append(append(signalLabel("register"), nonce...), k.rid...), k.authKey...)
	return ed25519.Sign(k.sign, msg)
}

// punchProof is HMAC-SHA256(authKey, L("punch") ‖ nonce ‖ sid).
func (k signalKeys) punchProof(nonce, sid []byte) []byte {
	mac := hmac.New(sha256.New, k.authKey)
	mac.Write(signalLabel("punch"))
	mac.Write(nonce)
	mac.Write(sid)
	return mac.Sum(nil)
}

// candidateList is the plaintext inside sealed. NAT is an addition of the
// clients (the service never reads sealed): what the sender's STUN probe
// found, so the other side can tell the user why a punch failed
// (docs/mesh-nat-traversal.md §8.3).
type candidateList struct {
	V     int      `json:"v"`
	TS    int64    `json:"ts"`
	Addrs []string `json:"addrs"`
	NAT   string   `json:"nat,omitempty"`
	// SDP carries a full WebRTC offer/answer SDP (with gathered ICE candidates)
	// when the peers use WebRTC ICE + DataChannel instead of raw QUIC punching.
	SDP string `json:"sdp,omitempty"`
}

// NAT kinds as a STUN probe from one socket to two servers sees them.
const (
	natUnknown   = ""
	natCone      = "cone"      // the same external port for both servers
	natSymmetric = "symmetric" // a different external port per server
	natBlocked   = "blocked"   // no STUN answer at all: UDP is blocked
	natOpen      = "open"      // the mapped address is one of our own
)

const (
	sealOffer  = "offer"
	sealAnswer = "answer"
)

func sealAAD(dir, rid string, sid []byte) []byte {
	return append(append(signalLabel(dir), rid...), sid...)
}

// seal encrypts a candidate list: iv ‖ AES-256-GCM(sealKey, iv, json, aad).
// iv is random unless given (test vectors).
func (k signalKeys) seal(dir string, sid []byte, list candidateList, iv []byte) ([]byte, error) {
	plain, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k.sealKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if iv == nil {
		iv = make([]byte, gcm.NonceSize())
		if _, err := rand.Read(iv); err != nil {
			return nil, err
		}
	}
	out := gcm.Seal(append([]byte(nil), iv...), iv, plain, sealAAD(dir, k.rid, sid))
	if len(out) > signalMaxSealed {
		return nil, errors.New("candidate list too large")
	}
	return out, nil
}

var errBadSealed = errors.New("sealed candidates do not open")

// open decrypts and checks a candidate list: it must open under sealKey for
// this direction, rid and sid, be fresh (±120 s of now) and hold at most
// eight parseable addresses. Anything else is errBadSealed, and the caller
// sends nothing anywhere (INV-R5).
func (k signalKeys) open(dir string, sid, sealed []byte, now time.Time) (candidateList, []netip.AddrPort, error) {
	if len(sealed) < 12+16 || len(sealed) > signalMaxSealed || len(sid) != signalSIDSize {
		return candidateList{}, nil, errBadSealed
	}
	block, err := aes.NewCipher(k.sealKey)
	if err != nil {
		return candidateList{}, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return candidateList{}, nil, err
	}
	plain, err := gcm.Open(nil, sealed[:12], sealed[12:], sealAAD(dir, k.rid, sid))
	if err != nil {
		return candidateList{}, nil, errBadSealed
	}
	var list candidateList
	if err := json.Unmarshal(plain, &list); err != nil || list.V != signalVersion {
		return candidateList{}, nil, errBadSealed
	}
	if d := now.Sub(time.Unix(list.TS, 0)); d > signalClockSkew || d < -signalClockSkew {
		return candidateList{}, nil, errBadSealed
	}
	if len(list.Addrs) > signalMaxAddrs {
		return candidateList{}, nil, errBadSealed
	}
	var addrs []netip.AddrPort
	for _, s := range list.Addrs {
		ap, err := netip.ParseAddrPort(s)
		if err != nil || !punchTargetOK(ap) {
			continue
		}
		addrs = append(addrs, netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()))
	}
	return list, addrs, nil
}

// punchTargetOK rules out addresses a punch must never send to: no
// unspecified, multicast or broadcast destinations, no port 0, no zones.
// Loopback stays allowed (a phone in the simulator, tests); it only ever
// reaches this machine.
func punchTargetOK(ap netip.AddrPort) bool {
	ip := ap.Addr().Unmap()
	if !ip.IsValid() || ap.Port() == 0 || ip.Zone() != "" {
		return false
	}
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) || isFakeIP(ip) {
		return false
	}
	return true
}

// sigMsg is one alcove-signal/1 frame. Binary fields are []byte so JSON
// carries them as standard padded base64, as the service requires.
type sigMsg struct {
	Trickle bool   `json:"trickle,omitempty"`
	T       string `json:"t"`
	V       int    `json:"v,omitempty"`
	Nonce   []byte `json:"nonce,omitempty"`
	IP      string `json:"ip,omitempty"`
	SigKey  []byte `json:"sigKey,omitempty"`
	AuthKey []byte `json:"authKey,omitempty"`
	Sig     []byte `json:"sig,omitempty"`
	TTL     int    `json:"ttl,omitempty"`
	SID     []byte `json:"sid,omitempty"`
	Proof   []byte `json:"proof,omitempty"`
	Sealed  []byte `json:"sealed,omitempty"`
	Code    string `json:"code,omitempty"`
	// Relay, in register, asks for relay sessions (PROTOCOL.md §7).
	Relay bool `json:"relay,omitempty"`
	// RelaySID and Token are a relay message's session and join token,
	// hex in the JSON (they go into a URL), so not the base64 SID above.
	RelaySID string `json:"-"`
	Token    string `json:"token,omitempty"`
	// The account group (PROTOCOL.md §8).
	GID      string        `json:"gid,omitempty"`
	GroupKey []byte        `json:"groupKey,omitempty"`
	Card     []byte        `json:"card,omitempty"`
	OK       *bool         `json:"ok,omitempty"`
	Members  []groupMember `json:"members,omitempty"`
}

// groupMember is one entry of a group listing.
type groupMember struct {
	RID  string `json:"rid"`
	Card []byte `json:"card"`
}

// signalEndpoint joins the service URL and a role's path. An http(s) URL
// is taken as its ws(s) counterpart.
func signalEndpoint(base, role, rid string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	switch {
	case strings.HasPrefix(base, "https://"):
		base = "wss://" + strings.TrimPrefix(base, "https://")
	case strings.HasPrefix(base, "http://"):
		base = "ws://" + strings.TrimPrefix(base, "http://")
	case !strings.Contains(base, "://"):
		base = "wss://" + base
	}
	return base + "/v1/" + role + "?rid=" + rid
}

// ValidSignalURL reports whether s can name a signaling service: a
// ws(s):// or http(s):// URL with a host and no query.
func ValidSignalURL(s string) bool {
	s = strings.TrimSpace(s)
	for _, p := range []string{"wss://", "ws://", "https://", "http://"} {
		if rest, ok := strings.CutPrefix(s, p); ok {
			host, _, _ := strings.Cut(rest, "/")
			return host != "" && !strings.ContainsAny(rest, " ?#")
		}
	}
	return false
}
