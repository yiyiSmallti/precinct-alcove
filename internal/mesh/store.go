// Package mesh implements Alcove's core multi-device E2EE networking,
// device trust store, pairing codes, identity binding, direct-first + relay
// transport, and bidirectional remote-control RPC sessions.
package mesh

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
)

// PeerRole controls what a paired remote device is permitted to do on this host.
const (
	RoleFull     = "full"     // full mirror control: workspaces, tasks, approvals, settings, plugins
	RoleReadOnly = "readonly" // observe workspaces, tasks, transcripts, and state only
)

// TrustedPeer is a paired device stored in mesh/peers.json.
type TrustedPeer struct {
	DeviceID     string   `json:"deviceId"`
	DeviceName   string   `json:"deviceName"`
	PublicKey    string   `json:"publicKey"` // base64 Ed25519 pubkey
	Fingerprint  string   `json:"fingerprint"`
	SafetyNumber string   `json:"safetyNumber"`
	DirectAddrs  []string `json:"directAddrs,omitempty"`
	RelayAddr    string   `json:"relayAddr,omitempty"`
	// Signal is the signaling service the peer said (in its pairing code)
	// it can be found through for hole punching; "" when it said none.
	Signal       string    `json:"signal,omitempty"`
	Role         string    `json:"role"` // RoleFull or RoleReadOnly
	AuthProvider string    `json:"authProvider,omitempty"`
	AccountLabel string    `json:"accountLabel,omitempty"`
	PairedAt     time.Time `json:"pairedAt"`
	LastSeen     time.Time `json:"lastSeen,omitempty"`
	// ControllerOnly marks a device that only controls this one (the mobile
	// app): it dials in and never listens, so it is never dialed or offered
	// as a device to switch to.
	ControllerOnly bool `json:"controllerOnly,omitempty"`
	// AccountGranted (phones only) records that the user handed this
	// desktop's account to the phone; see AccountGrant.
	AccountGranted bool `json:"accountGranted,omitempty"`
}

// PubKey decodes the peer's Ed25519 public key.
func (p TrustedPeer) PubKey() (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(p.PublicKey)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid peer public key")
	}
	return ed25519.PublicKey(b), nil
}

// PairingInvite is encoded into a shareable one-time pairing string.
type PairingInvite struct {
	Version    int      `json:"v"`
	DeviceID   string   `json:"id"`
	DeviceName string   `json:"name"`
	PublicKey  string   `json:"pub"`
	Token      string   `json:"tok"`
	Addrs      []string `json:"addrs,omitempty"`
	RelayAddr  string   `json:"relay,omitempty"`
	// Signal is the signaling service the device registers at for hole
	// punching (docs/mesh-nat-traversal.md §8.0), when it is turned on.
	Signal    string    `json:"sig,omitempty"`
	ExpiresAt time.Time `json:"exp"`
}

const pairPrefix = "alcove-pair:v1:"

// EncodeInvite encodes inv into a compact copyable pairing code.
func EncodeInvite(inv PairingInvite) (string, error) {
	inv.Version = 1
	b, err := json.Marshal(inv)
	if err != nil {
		return "", err
	}
	return pairPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeInvite parses a pairing string produced by EncodeInvite.
func DecodeInvite(code string) (PairingInvite, error) {
	code = strings.TrimSpace(code)
	if !strings.HasPrefix(code, pairPrefix) {
		return PairingInvite{}, errors.New("配对码格式无效（应以 alcove-pair:v1: 开头）")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, pairPrefix))
	if err != nil {
		return PairingInvite{}, fmt.Errorf("配对码解码失败：%w", err)
	}
	var inv PairingInvite
	if err := json.Unmarshal(raw, &inv); err != nil {
		return PairingInvite{}, fmt.Errorf("配对码内容无效：%w", err)
	}
	if inv.Version != 1 || inv.DeviceID == "" || inv.PublicKey == "" || inv.Token == "" {
		return PairingInvite{}, errors.New("配对码缺少必要字段")
	}
	if !inv.ExpiresAt.IsZero() && time.Now().UTC().After(inv.ExpiresAt) {
		return PairingInvite{}, errors.New("配对码已过期，请在目标设备上重新生成")
	}
	return inv, nil
}

// PeerStore persists trusted peers and explicit revocations on disk.
type PeerStore struct {
	Path string
	mu   sync.Mutex
}

func (s *PeerStore) revokedPath() string {
	if s.Path == "" {
		return ""
	}
	return strings.TrimSuffix(s.Path, ".json") + "-revoked.json"
}

// IsRevoked reports whether deviceID was explicitly revoked and must not be
// automatically re-trusted. If the revocation list cannot be read or parsed
// it fails closed and reports every device as revoked.
func (s *PeerStore) IsRevoked(deviceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadRevokedLocked()
	if err != nil {
		return true
	}
	return m[deviceID]
}

// MarkRevoked persists an explicit revocation for deviceID. A damaged
// revocation list is never silently replaced: the entries that can still be
// recovered are kept and the damaged file is preserved next to it.
func (s *PeerStore) MarkRevoked(deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revokedPath() == "" {
		return nil
	}
	m, err := s.loadRevokedLocked()
	if err != nil {
		m = s.salvageRevokedLocked()
	}
	m[deviceID] = true
	return fsutil.WriteJSON(s.revokedPath(), m, 0o600)
}

// ClearRevoked lifts an explicit revocation after manual re-pairing.
func (s *PeerStore) ClearRevoked(deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revokedPath() == "" {
		return nil
	}
	m, err := s.loadRevokedLocked()
	if err != nil {
		return fmt.Errorf("read revoked devices: %w", err)
	}
	if !m[deviceID] {
		return nil
	}
	delete(m, deviceID)
	return fsutil.WriteJSON(s.revokedPath(), m, 0o600)
}

// loadRevokedLocked reads the revocation list. A missing file is an empty
// list; any other read or parse error is returned so callers can fail closed.
func (s *PeerStore) loadRevokedLocked() (map[string]bool, error) {
	m := map[string]bool{}
	if p := s.revokedPath(); p != "" {
		if err := fsutil.ReadJSON(p, &m); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if m == nil {
		m = map[string]bool{}
	}
	return m, nil
}

// salvageRevokedLocked recovers every complete `"id": true` entry from a
// damaged revocation list (e.g. a truncated write) and keeps a copy of the
// damaged file as <name>.corrupt.
func (s *PeerStore) salvageRevokedLocked() map[string]bool {
	m := map[string]bool{}
	p := s.revokedPath()
	raw, err := os.ReadFile(p)
	if err != nil {
		return m
	}
	_ = os.WriteFile(p+".corrupt", raw, 0o600)
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return m
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			break
		}
		key, ok := keyTok.(string)
		if !ok {
			break
		}
		valTok, err := dec.Token()
		if err != nil {
			break
		}
		if v, ok := valTok.(bool); ok && v {
			m[key] = true
		}
	}
	return m
}

// List returns all trusted peers sorted by name.
func (s *PeerStore) List() ([]TrustedPeer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

func (s *PeerStore) listLocked() ([]TrustedPeer, error) {
	var peers []TrustedPeer
	if err := fsutil.ReadJSON(s.Path, &peers); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	sort.Slice(peers, func(i, j int) bool {
		if peers[i].DeviceName != peers[j].DeviceName {
			return peers[i].DeviceName < peers[j].DeviceName
		}
		return peers[i].DeviceID < peers[j].DeviceID
	})
	return peers, nil
}

// Get finds a trusted peer by device ID.
func (s *PeerStore) Get(deviceID string) (*TrustedPeer, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	peers, err := s.listLocked()
	if err != nil {
		return nil, false, err
	}
	for _, p := range peers {
		if p.DeviceID == deviceID {
			cp := p
			return &cp, true, nil
		}
	}
	return nil, false, nil
}

// Upsert inserts or updates a trusted peer.
func (s *PeerStore) Upsert(peer TrustedPeer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if peer.Role == "" {
		peer.Role = RoleFull
	}
	peers, err := s.listLocked()
	if err != nil {
		return err
	}
	replaced := false
	for i := range peers {
		if peers[i].DeviceID == peer.DeviceID {
			if peer.PairedAt.IsZero() {
				peer.PairedAt = peers[i].PairedAt
			}
			peers[i] = peer
			replaced = true
			break
		}
	}
	if !replaced {
		if peer.PairedAt.IsZero() {
			peer.PairedAt = time.Now().UTC()
		}
		peers = append(peers, peer)
	}
	return fsutil.WriteJSON(s.Path, peers, 0o600)
}

// Touch updates the connection metadata (LastSeen, DeviceName, DirectAddrs)
// of an existing trusted peer whose public key still equals publicKey. It
// never creates a record and never changes its role, key or pairing data, so
// a connection that was authorized from an older snapshot cannot resurrect a
// revoked device or undo a concurrent role change. It reports whether the
// record was found.
func (s *PeerStore) Touch(deviceID, publicKey, deviceName string, directAddrs []string, lastSeen time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	peers, err := s.listLocked()
	if err != nil {
		return false, err
	}
	for i := range peers {
		if peers[i].DeviceID != deviceID {
			continue
		}
		if peers[i].PublicKey != publicKey {
			return false, nil
		}
		peers[i].LastSeen = lastSeen
		if deviceName != "" {
			peers[i].DeviceName = deviceName
		}
		if len(directAddrs) > 0 {
			peers[i].DirectAddrs = directAddrs
		}
		return true, fsutil.WriteJSON(s.Path, peers, 0o600)
	}
	return false, nil
}

// Remove deletes a trusted peer (revoking its access).
func (s *PeerStore) Remove(deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	peers, err := s.listLocked()
	if err != nil {
		return err
	}
	out := peers[:0]
	for _, p := range peers {
		if p.DeviceID != deviceID {
			out = append(out, p)
		}
	}
	return fsutil.WriteJSON(s.Path, out, 0o600)
}

// SetRole changes a trusted peer's role (RoleFull or RoleReadOnly).
func (s *PeerStore) SetRole(deviceID, role string) error {
	if role != RoleFull && role != RoleReadOnly {
		return fmt.Errorf("invalid role %q", role)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	peers, err := s.listLocked()
	if err != nil {
		return err
	}
	for i := range peers {
		if peers[i].DeviceID == deviceID {
			peers[i].Role = role
			return fsutil.WriteJSON(s.Path, peers, 0o600)
		}
	}
	return fmt.Errorf("unknown peer %s", deviceID)
}

func makeTrustedPeer(localPub ed25519.PublicKey, deviceID, deviceName string, pub ed25519.PublicKey, addrs []string, relayAddr, provider, accountLabel string) TrustedPeer {
	return TrustedPeer{
		DeviceID:     deviceID,
		DeviceName:   deviceName,
		PublicKey:    base64.StdEncoding.EncodeToString(pub),
		Fingerprint:  identity.Fingerprint(pub),
		SafetyNumber: identity.SafetyNumber(localPub, pub),
		DirectAddrs:  addrs,
		RelayAddr:    relayAddr,
		Role:         RoleFull,
		AuthProvider: provider,
		AccountLabel: accountLabel,
		PairedAt:     time.Now().UTC(),
		LastSeen:     time.Now().UTC(),
	}
}

func newPairToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SetAccountGranted records whether the user handed the account to the
// trusted phone deviceID.
func (s *PeerStore) SetAccountGranted(deviceID string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	peers, err := s.listLocked()
	if err != nil {
		return err
	}
	for i := range peers {
		if peers[i].DeviceID == deviceID {
			peers[i].AccountGranted = on
			return fsutil.WriteJSON(s.Path, peers, 0o600)
		}
	}
	return errors.New("peer not found")
}

// saveAccountPeer never lifts a revocation or replaces an existing key or role.
func (s *PeerStore) saveAccountPeer(p TrustedPeer) (TrustedPeer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	revoked, err := s.loadRevokedLocked()
	if err != nil || revoked[p.DeviceID] {
		return TrustedPeer{}, errNoLongerTrusted
	}
	peers, err := s.listLocked()
	if err != nil {
		return TrustedPeer{}, err
	}
	for i, old := range peers {
		if old.DeviceID != p.DeviceID {
			continue
		}
		if old.PublicKey != p.PublicKey || old.ControllerOnly != p.ControllerOnly {
			return TrustedPeer{}, errNoLongerTrusted
		}
		if p.Signal != "" {
			old.Signal = p.Signal
		}
		if len(p.DirectAddrs) > 0 {
			old.DirectAddrs = p.DirectAddrs
		}
		old.LastSeen = p.LastSeen
		peers[i] = old
		return old, fsutil.WriteJSON(s.Path, peers, 0o600)
	}
	return p, fsutil.WriteJSON(s.Path, append(peers, p), 0o600)
}
