// Package crypto implements Alcove's multi-device end-to-end encryption
// protocol (alcove-e2ee/1).
//
// Every peer-to-peer connection—whether direct LAN/Tailscale TCP or relayed
// through an untrusted blind relay—runs an ephemeral X25519 key exchange
// authenticated with both peers' persistent Ed25519 device keys, followed by
// AES-256-GCM authenticated framing with strictly monotonic nonces.
// Relays and identity providers never see plaintext traffic or session keys.
package crypto

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
)

const (
	// ProtocolVersion identifies the E2EE wire protocol in handshake transcripts.
	ProtocolVersion = "alcove-e2ee/1"

	maxHandshakeFrame = 64 * 1024        // 64 KiB max handshake payload
	maxDataFrame      = 16 * 1024 * 1024 // 16 MiB max encrypted payload frame
	maxChunkSize      = 32 * 1024        // 32 KiB per encrypted write frame
)

// LocalPeer describes the local device participating in a handshake.
type LocalPeer struct {
	DeviceID   string
	DeviceName string
	PrivateKey ed25519.PrivateKey
	// PairToken is an optional one-time pairing secret sent by an initiator
	// during initial device pairing (transmitted inside the encrypted handshake
	// payload, never in cleartext).
	PairToken string
	// AuthClaim is an optional signed identity claim (e.g. OIDC/OAuth binding)
	// presented inside the encrypted handshake payload.
	AuthClaim json.RawMessage
	// ProofClaim is an optional client-side variant of AuthClaim that carries
	// a reusable identity-provider proof token. It replaces AuthClaim only
	// after the server has proven knowledge of AccountSecret for this
	// transcript, so a device that merely claims to be on the same account
	// never receives the token. Servers ignore it.
	ProofClaim json.RawMessage
	// DirectAddrs are this device's reachable direct TCP addresses exchanged
	// inside the encrypted handshake so both sides can dial each other directly.
	DirectAddrs []string
	// ReverseRPC advertises desktop support for calls back over this stream.
	ReverseRPC bool
	// KnockKey (client only) is the server's Ed25519 public key as the client
	// expects it. When set, the ClientHello carries the knock k (see
	// KnockMAC), which a server requires from connections that arrive from
	// public addresses before it sends a single byte.
	KnockKey ed25519.PublicKey
	// RequireKnock (server only) makes the server close the connection
	// without writing anything unless the ClientHello carries a valid knock.
	// Set it for connections from public source addresses. A knock that is
	// present is always checked, required or not.
	RequireKnock bool
	// AccountSecret is an optional shared secret derived from the user's bound
	// account + trust passphrase. It is NEVER transmitted; only a per-transcript
	// HMAC-SHA256 proof is exchanged so malicious relays or peers cannot steal
	// any reusable credentials.
	AccountSecret []byte
}

// RemotePeer is the authenticated identity of the peer after a successful handshake.
type RemotePeer struct {
	DeviceID        string
	DeviceName      string
	PublicKey       ed25519.PublicKey
	Fingerprint     string
	SafetyNumber    string
	PairToken       string
	AuthClaim       json.RawMessage
	DirectAddrs     []string
	AccountVerified bool // true when peer proved knowledge of AccountSecret for this transcript
	// AccountProofPending is set on the client side while the server's account
	// proof has not been received yet: servers only reveal their AccountMAC in
	// the final ack, after the client has proven knowledge of the same secret,
	// so unauthenticated clients never obtain an offline passphrase oracle.
	// The client Authorizer is invoked a second time with the final
	// AccountVerified value once the ack has been processed.
	AccountProofPending bool
	// AuthClaimPending is set on the client side while the server's
	// AuthClaim has not been received yet: servers send it with the final
	// ack, only to clients they authorized. The client Authorizer is invoked
	// a second time with the claim once the ack has been processed; an
	// authorizer that needs the claim should accept while this is set and
	// decide on the second call.
	AuthClaimPending bool
	// Controller is set by a device that only controls others and never
	// accepts connections (the mobile app), so it is not offered as a
	// device to switch to.
	Controller bool
	ReverseRPC bool
}

// Authorizer decides whether an authenticated peer is allowed to complete
// the connection (e.g., already trusted, valid pairing token, or matching
// OIDC/OAuth account).
type Authorizer func(peer RemotePeer) error

// ackWire is the server's final encrypted handshake message.
type ackWire struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// AccountMAC is the server's account proof. It is only sent to clients
	// that already proved knowledge of the same AccountSecret (see INV-C11).
	AccountMAC []byte `json:"accountMac,omitempty"`
	// AuthClaim is the server's signed identity claim. It travels in the
	// final ack, so only an authorized client learns the account it is bound
	// to; older servers sent it in ServerAuth.
	AuthClaim json.RawMessage `json:"authClaim,omitempty"`
	// ClaimWanted marks an interim ack: the client announced ClaimFollows and
	// proved the account secret, so the server has sent its own proof above
	// and now waits for the client's proof claim before authorizing.
	ClaimWanted bool `json:"claimWanted,omitempty"`
}

// claimWire is the client's follow-up frame carrying its proof claim, sent
// only after it has verified the server's AccountMAC.
type claimWire struct {
	AuthClaim json.RawMessage `json:"authClaim"`
}

type helloWire struct {
	Protocol  string `json:"p"`
	Ephemeral []byte `json:"e"` // 32-byte X25519 public key
	Nonce     []byte `json:"n"` // 32-byte random nonce
	// Knock (client hello only) proves the client knows the server's public
	// key; see KnockMAC.
	Knock []byte `json:"k,omitempty"`
}

// ErrKnockRejected is returned by HandshakeServer when the ClientHello lacks
// a required knock or carries a wrong one. Nothing has been written to the
// connection.
var ErrKnockRejected = errors.New("client hello knock missing or invalid")

// KnockMAC computes the knock a client puts in its ClientHello:
//
//	k = HMAC-SHA256(key = SHA256("alcove-knock/1" ‖ server Ed25519 public key),
//	                msg = client ephemeral public key ‖ client nonce)
//
// Anyone who can reach the port but does not know the server's public key
// (from a pairing code, the trust store or the account device list) cannot
// produce it, so a server that requires it looks silent to scanners.
func KnockMAC(serverPub ed25519.PublicKey, ephemeral, nonce []byte) []byte {
	key := sha256.Sum256(append([]byte("alcove-knock/1"), serverPub...))
	mac := hmac.New(sha256.New, key[:])
	mac.Write(ephemeral)
	mac.Write(nonce)
	return mac.Sum(nil)
}

type authPayload struct {
	DeviceID    string          `json:"deviceId"`
	DeviceName  string          `json:"deviceName"`
	PublicKey   []byte          `json:"pubKey"` // 32-byte Ed25519 public key
	Signature   []byte          `json:"sig"`    // 64-byte Ed25519 signature over transcript
	PairToken   string          `json:"pairToken,omitempty"`
	AuthClaim   json.RawMessage `json:"authClaim,omitempty"`
	DirectAddrs []string        `json:"directAddrs,omitempty"`
	AccountMAC  []byte          `json:"accountMac,omitempty"`
	// ClaimFollows (client only) asks the server to prove the account secret
	// first; the client then sends its proof claim in a follow-up frame.
	ClaimFollows bool `json:"claimFollows,omitempty"`
	// Controller (client only) marks a controller-only device; see
	// RemotePeer.Controller.
	Controller bool `json:"controller,omitempty"`
	ReverseRPC bool `json:"reverseRPC,omitempty"`
}

// SecureConn wraps an underlying stream with AES-256-GCM authenticated encryption.
// It implements io.ReadWriteCloser so upper layers (such as jsonrpc.Conn) operate
// transparently over the E2EE tunnel.
type SecureConn struct {
	raw  io.ReadWriteCloser
	peer RemotePeer

	rmu   sync.Mutex
	rRaw  *bufio.Reader // raw, read ahead: a frame's header and body in one read
	rAEAD cipher.AEAD
	rSalt [4]byte
	rSeq  uint64
	rBuf  []byte // leftover decrypted bytes from last frame
	rMem  []byte // frame buffer reused across frames, decrypted in place

	wmu    sync.Mutex
	wAEAD  cipher.AEAD
	wSalt  [4]byte
	wSeq   uint64
	wMem   []byte // frame buffer reused across writes
	closed atomic.Bool
}

// frameReuse bounds the frame buffers a connection keeps between frames.
const frameReuse = 64 << 10

// Peer returns the cryptographically verified remote peer identity.
func (c *SecureConn) Peer() RemotePeer { return c.peer }

// HandshakeClient runs the initiator side of alcove-e2ee/1 over raw.
func HandshakeClient(raw io.ReadWriteCloser, local LocalPeer, auth Authorizer) (*SecureConn, error) {
	if len(local.PrivateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid local Ed25519 private key")
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("x25519 keygen: %w", err)
	}
	clientNonce := make([]byte, 32)
	if _, err := rand.Read(clientNonce); err != nil {
		return nil, err
	}
	cHello := helloWire{
		Protocol:  ProtocolVersion,
		Ephemeral: ephPriv.PublicKey().Bytes(),
		Nonce:     clientNonce,
	}
	if len(local.KnockKey) == ed25519.PublicKeySize {
		cHello.Knock = KnockMAC(local.KnockKey, cHello.Ephemeral, clientNonce)
	}
	cHelloBytes, err := json.Marshal(cHello)
	if err != nil {
		return nil, err
	}
	if err := writeRawFrame(raw, cHelloBytes); err != nil {
		return nil, fmt.Errorf("send client hello: %w", err)
	}

	sHelloBytes, err := readRawFrame(raw, maxHandshakeFrame)
	if err != nil {
		return nil, fmt.Errorf("read server hello: %w", err)
	}
	var sHello helloWire
	if err := json.Unmarshal(sHelloBytes, &sHello); err != nil {
		return nil, fmt.Errorf("decode server hello: %w", err)
	}
	if sHello.Protocol != ProtocolVersion || len(sHello.Nonce) != 32 {
		return nil, errors.New("incompatible E2EE protocol version or server hello")
	}
	serverEphPub, err := ecdh.X25519().NewPublicKey(sHello.Ephemeral)
	if err != nil {
		return nil, fmt.Errorf("invalid server ephemeral key: %w", err)
	}
	shared, err := ephPriv.ECDH(serverEphPub)
	if err != nil {
		return nil, fmt.Errorf("x25519 shared secret: %w", err)
	}
	defer zeroBytes(shared)

	transcript := handshakeTranscript(cHelloBytes, sHelloBytes)
	hsC2S, hsS2C, err := deriveHandshakeAEADs(shared, transcript)
	if err != nil {
		return nil, err
	}

	// Read and decrypt ServerAuth.
	sAuthEnc, err := readRawFrame(raw, maxHandshakeFrame)
	if err != nil {
		return nil, fmt.Errorf("read server auth: %w", err)
	}
	sAuthPlain, err := openHandshake(hsS2C, 1, sAuthEnc, transcript)
	if err != nil {
		return nil, fmt.Errorf("decrypt server auth: %w", err)
	}
	var sAuth authPayload
	if err := json.Unmarshal(sAuthPlain, &sAuth); err != nil {
		return nil, fmt.Errorf("decode server auth: %w", err)
	}
	peer, err := verifyPeerAuth("server", sAuth, transcript, local.PrivateKey.Public().(ed25519.PublicKey), local.AccountSecret)
	if err != nil {
		return nil, err
	}
	// Servers no longer disclose their AccountMAC before authenticating the
	// client; the proof (if any) arrives with the ack. Older servers still send
	// it in ServerAuth and are verified above.
	peer.AccountProofPending = len(local.AccountSecret) > 0 && len(sAuth.AccountMAC) == 0
	// Likewise the server's AuthClaim: older servers sent it in ServerAuth,
	// newer ones only in the final ack.
	peer.AuthClaimPending = len(sAuth.AuthClaim) == 0
	if auth != nil {
		if err := auth(peer); err != nil {
			return nil, fmt.Errorf("authorize server: %w", err)
		}
	}

	// Build and send encrypted ClientAuth. A proof claim (reusable IdP token)
	// goes out only to a server that has already proven the account secret:
	// a legacy server proves it in ServerAuth; otherwise the claim is
	// deferred until the server's proof in the interim ack has been checked.
	localPub := local.PrivateKey.Public().(ed25519.PublicKey)
	sig := ed25519.Sign(local.PrivateKey, signInput("client", transcript))
	claim := local.AuthClaim
	deferClaim := false
	if len(local.ProofClaim) > 0 {
		switch {
		case peer.AccountVerified:
			claim = local.ProofClaim
		case peer.AccountProofPending:
			deferClaim = true
		}
	}
	cAuth := authPayload{
		DeviceID:     local.DeviceID,
		DeviceName:   local.DeviceName,
		PublicKey:    localPub,
		Signature:    sig,
		PairToken:    local.PairToken,
		AuthClaim:    claim,
		DirectAddrs:  local.DirectAddrs,
		AccountMAC:   computeAccountMAC(local.AccountSecret, "client", transcript),
		ClaimFollows: deferClaim,
		ReverseRPC:   local.ReverseRPC,
	}
	cAuthPlain, err := json.Marshal(cAuth)
	if err != nil {
		return nil, err
	}
	cAuthEnc := sealHandshake(hsC2S, 1, cAuthPlain, transcript)
	if err := writeRawFrame(raw, cAuthEnc); err != nil {
		return nil, fmt.Errorf("send client auth: %w", err)
	}

	// Wait for encrypted server OK acknowledgment so auth rejections fail handshake cleanly.
	ackEnc, err := readRawFrame(raw, maxHandshakeFrame)
	if err != nil {
		return nil, fmt.Errorf("read server ack: %w", err)
	}
	ackPlain, err := openHandshake(hsS2C, 2, ackEnc, transcript)
	if err != nil {
		return nil, fmt.Errorf("decrypt server ack: %w", err)
	}
	var ack ackWire
	if err := json.Unmarshal(ackPlain, &ack); err != nil || !ack.OK {
		if ack.Error != "" {
			return nil, fmt.Errorf("remote rejected connection: %s", ack.Error)
		}
		return nil, errors.New("remote rejected connection")
	}
	if ack.ClaimWanted {
		// Interim ack: verify the server's account proof and re-authorize it
		// BEFORE the proof claim leaves this device.
		if !deferClaim {
			return nil, errors.New("server requested a proof claim that was not offered")
		}
		want := computeAccountMAC(local.AccountSecret, "server", transcript)
		if len(ack.AccountMAC) == 0 || !hmac.Equal(ack.AccountMAC, want) {
			return nil, errors.New("server failed account proof; proof claim withheld")
		}
		peer.AccountProofPending = false
		peer.AccountVerified = true
		if auth != nil {
			if err := auth(peer); err != nil {
				return nil, fmt.Errorf("authorize server: %w", err)
			}
		}
		claimPlain, err := json.Marshal(claimWire{AuthClaim: local.ProofClaim})
		if err != nil {
			return nil, err
		}
		if err := writeRawFrame(raw, sealHandshake(hsC2S, 2, claimPlain, transcript)); err != nil {
			return nil, fmt.Errorf("send proof claim: %w", err)
		}
		finEnc, err := readRawFrame(raw, maxHandshakeFrame)
		if err != nil {
			return nil, fmt.Errorf("read server ack: %w", err)
		}
		finPlain, err := openHandshake(hsS2C, 3, finEnc, transcript)
		if err != nil {
			return nil, fmt.Errorf("decrypt server ack: %w", err)
		}
		var fin ackWire
		if err := json.Unmarshal(finPlain, &fin); err != nil || !fin.OK || fin.ClaimWanted {
			if fin.Error != "" {
				return nil, fmt.Errorf("remote rejected connection: %s", fin.Error)
			}
			return nil, errors.New("remote rejected connection")
		}
		if peer.AuthClaimPending {
			peer.AuthClaimPending = false
			peer.AuthClaim = fin.AuthClaim
			if auth != nil {
				if err := auth(peer); err != nil {
					return nil, fmt.Errorf("authorize server: %w", err)
				}
			}
		}
		return newSecureConn(raw, peer, shared, transcript, true)
	}
	if peer.AccountProofPending || peer.AuthClaimPending {
		if peer.AuthClaimPending {
			peer.AuthClaimPending = false
			peer.AuthClaim = ack.AuthClaim
		}
		if peer.AccountProofPending {
			peer.AccountProofPending = false
			if len(ack.AccountMAC) > 0 {
				want := computeAccountMAC(local.AccountSecret, "server", transcript)
				peer.AccountVerified = hmac.Equal(ack.AccountMAC, want)
			}
		}
		if auth != nil {
			if err := auth(peer); err != nil {
				return nil, fmt.Errorf("authorize server: %w", err)
			}
		}
	}

	return newSecureConn(raw, peer, shared, transcript, true)
}

// HandshakeServer runs the responder side of alcove-e2ee/1 over raw.
func HandshakeServer(raw io.ReadWriteCloser, local LocalPeer, auth Authorizer) (*SecureConn, error) {
	if len(local.PrivateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid local Ed25519 private key")
	}
	cHelloBytes, err := readRawFrame(raw, maxHandshakeFrame)
	if err != nil {
		return nil, fmt.Errorf("read client hello: %w", err)
	}
	var cHello helloWire
	if err := json.Unmarshal(cHelloBytes, &cHello); err != nil {
		return nil, fmt.Errorf("decode client hello: %w", err)
	}
	if cHello.Protocol != ProtocolVersion || len(cHello.Nonce) != 32 {
		return nil, errors.New("incompatible E2EE protocol version or client hello")
	}
	localPub := local.PrivateKey.Public().(ed25519.PublicKey)
	if len(cHello.Knock) > 0 || local.RequireKnock {
		want := KnockMAC(localPub, cHello.Ephemeral, cHello.Nonce)
		if !hmac.Equal(cHello.Knock, want) {
			return nil, ErrKnockRejected
		}
	}
	clientEphPub, err := ecdh.X25519().NewPublicKey(cHello.Ephemeral)
	if err != nil {
		return nil, fmt.Errorf("invalid client ephemeral key: %w", err)
	}

	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("x25519 keygen: %w", err)
	}
	serverNonce := make([]byte, 32)
	if _, err := rand.Read(serverNonce); err != nil {
		return nil, err
	}
	sHello := helloWire{
		Protocol:  ProtocolVersion,
		Ephemeral: ephPriv.PublicKey().Bytes(),
		Nonce:     serverNonce,
	}
	sHelloBytes, err := json.Marshal(sHello)
	if err != nil {
		return nil, err
	}
	if err := writeRawFrame(raw, sHelloBytes); err != nil {
		return nil, fmt.Errorf("send server hello: %w", err)
	}

	shared, err := ephPriv.ECDH(clientEphPub)
	if err != nil {
		return nil, fmt.Errorf("x25519 shared secret: %w", err)
	}
	defer zeroBytes(shared)

	transcript := handshakeTranscript(cHelloBytes, sHelloBytes)
	hsC2S, hsS2C, err := deriveHandshakeAEADs(shared, transcript)
	if err != nil {
		return nil, err
	}

	// Send encrypted ServerAuth.
	sig := ed25519.Sign(local.PrivateKey, signInput("server", transcript))
	sAuth := authPayload{
		DeviceID:    local.DeviceID,
		DeviceName:  local.DeviceName,
		PublicKey:   localPub,
		Signature:   sig,
		DirectAddrs: local.DirectAddrs,
		// AuthClaim (the bound account's issuer, subject and display name)
		// is withheld until the final ack, like AccountMAC.
		// AccountMAC is deliberately withheld here: ServerAuth goes to any
		// unauthenticated client, and the MAC over a low-entropy passphrase
		// would be an offline dictionary oracle. It is sent with the ack once
		// the client has proven knowledge of the same secret.
	}
	sAuthPlain, err := json.Marshal(sAuth)
	if err != nil {
		return nil, err
	}
	if err := writeRawFrame(raw, sealHandshake(hsS2C, 1, sAuthPlain, transcript)); err != nil {
		return nil, fmt.Errorf("send server auth: %w", err)
	}

	// Read and verify ClientAuth.
	cAuthEnc, err := readRawFrame(raw, maxHandshakeFrame)
	if err != nil {
		return nil, fmt.Errorf("read client auth: %w", err)
	}
	cAuthPlain, err := openHandshake(hsC2S, 1, cAuthEnc, transcript)
	if err != nil {
		return nil, fmt.Errorf("decrypt client auth: %w", err)
	}
	var cAuth authPayload
	if err := json.Unmarshal(cAuthPlain, &cAuth); err != nil {
		return nil, fmt.Errorf("decode client auth: %w", err)
	}
	peer, err := verifyPeerAuth("client", cAuth, transcript, localPub, local.AccountSecret)
	if err != nil {
		sendServerAck(raw, hsS2C, transcript, false, err.Error())
		return nil, err
	}
	var ackMAC []byte
	if peer.AccountVerified {
		ackMAC = computeAccountMAC(local.AccountSecret, "server", transcript)
	}
	ackSeq := uint64(2)
	if cAuth.ClaimFollows && peer.AccountVerified {
		// The client proved the account secret and holds back its proof claim
		// until we prove it too: send our proof, then read the claim.
		if err := writeServerAck(raw, hsS2C, 2, transcript, ackWire{OK: true, AccountMAC: ackMAC, ClaimWanted: true}); err != nil {
			return nil, fmt.Errorf("send server ack: %w", err)
		}
		clEnc, err := readRawFrame(raw, maxHandshakeFrame)
		if err != nil {
			return nil, fmt.Errorf("read proof claim: %w", err)
		}
		clPlain, err := openHandshake(hsC2S, 2, clEnc, transcript)
		if err != nil {
			return nil, fmt.Errorf("decrypt proof claim: %w", err)
		}
		var cl claimWire
		if err := json.Unmarshal(clPlain, &cl); err != nil {
			return nil, fmt.Errorf("decode proof claim: %w", err)
		}
		peer.AuthClaim = cl.AuthClaim
		ackSeq, ackMAC = 3, nil
	}
	if auth != nil {
		if err := auth(peer); err != nil {
			writeServerAck(raw, hsS2C, ackSeq, transcript, ackWire{OK: false, Error: err.Error()})
			return nil, fmt.Errorf("authorize client: %w", err)
		}
	}
	if err := writeServerAck(raw, hsS2C, ackSeq, transcript, ackWire{OK: true, AccountMAC: ackMAC, AuthClaim: local.AuthClaim}); err != nil {
		return nil, fmt.Errorf("send server ack: %w", err)
	}

	return newSecureConn(raw, peer, shared, transcript, false)
}

func sendServerAck(raw io.Writer, hsS2C cipher.AEAD, transcript []byte, ok bool, errMsg string) error {
	return writeServerAck(raw, hsS2C, 2, transcript, ackWire{OK: ok, Error: errMsg})
}

func writeServerAck(raw io.Writer, hsS2C cipher.AEAD, seq uint64, transcript []byte, ack ackWire) error {
	b, _ := json.Marshal(ack)
	return writeRawFrame(raw, sealHandshake(hsS2C, seq, b, transcript))
}

func verifyPeerAuth(role string, p authPayload, transcript []byte, localPub ed25519.PublicKey, accountSecret []byte) (RemotePeer, error) {
	if p.DeviceID == "" || len(p.PublicKey) != ed25519.PublicKeySize || len(p.Signature) != ed25519.SignatureSize {
		return RemotePeer{}, errors.New("malformed peer auth payload")
	}
	pub := ed25519.PublicKey(p.PublicKey)
	if !ed25519.Verify(pub, signInput(role, transcript), p.Signature) {
		return RemotePeer{}, errors.New("peer Ed25519 signature verification failed")
	}
	acctOK := false
	if len(accountSecret) > 0 && len(p.AccountMAC) > 0 {
		want := computeAccountMAC(accountSecret, role, transcript)
		acctOK = hmac.Equal(p.AccountMAC, want)
	}
	return RemotePeer{
		DeviceID:        p.DeviceID,
		DeviceName:      p.DeviceName,
		PublicKey:       pub,
		Fingerprint:     identity.Fingerprint(pub),
		SafetyNumber:    identity.SafetyNumber(localPub, pub),
		PairToken:       p.PairToken,
		AuthClaim:       p.AuthClaim,
		DirectAddrs:     p.DirectAddrs,
		AccountVerified: acctOK,
		Controller:      role == "client" && p.Controller,
		ReverseRPC:      role == "client" && !p.Controller && p.ReverseRPC,
	}, nil
}

func computeAccountMAC(secret []byte, role string, transcript []byte) []byte {
	if len(secret) == 0 {
		return nil
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("alcove-acct-v1:"))
	mac.Write([]byte(role))
	mac.Write([]byte{':'})
	mac.Write(transcript)
	return mac.Sum(nil)
}

func handshakeTranscript(cHello, sHello []byte) []byte {
	h := sha256.New()
	h.Write([]byte(ProtocolVersion))
	h.Write([]byte{0})
	h.Write(cHello)
	h.Write([]byte{0})
	h.Write(sHello)
	return h.Sum(nil)
}

func signInput(role string, transcript []byte) []byte {
	out := make([]byte, 0, len(ProtocolVersion)+len(role)+2+len(transcript))
	out = append(out, ProtocolVersion...)
	out = append(out, ':')
	out = append(out, role...)
	out = append(out, ':')
	out = append(out, transcript...)
	return out
}

func deriveHandshakeAEADs(shared, transcript []byte) (c2s, s2c cipher.AEAD, err error) {
	c2sKey, err := hkdf.Key(sha256.New, shared, transcript, "alcove-e2ee/1/hs-c2s", 32)
	if err != nil {
		return nil, nil, err
	}
	s2cKey, err := hkdf.Key(sha256.New, shared, transcript, "alcove-e2ee/1/hs-s2c", 32)
	if err != nil {
		return nil, nil, err
	}
	defer zeroBytes(c2sKey)
	defer zeroBytes(s2cKey)
	c2s, err = newGCM(c2sKey)
	if err != nil {
		return nil, nil, err
	}
	s2c, err = newGCM(s2cKey)
	return c2s, s2c, err
}

func newSecureConn(raw io.ReadWriteCloser, peer RemotePeer, shared, transcript []byte, isClient bool) (*SecureConn, error) {
	c2sMat, err := hkdf.Key(sha256.New, shared, transcript, "alcove-e2ee/1/app-c2s", 36)
	if err != nil {
		return nil, err
	}
	s2cMat, err := hkdf.Key(sha256.New, shared, transcript, "alcove-e2ee/1/app-s2c", 36)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(c2sMat)
	defer zeroBytes(s2cMat)

	c2sAEAD, err := newGCM(c2sMat[:32])
	if err != nil {
		return nil, err
	}
	s2cAEAD, err := newGCM(s2cMat[:32])
	if err != nil {
		return nil, err
	}
	var c2sSalt, s2cSalt [4]byte
	copy(c2sSalt[:], c2sMat[32:36])
	copy(s2cSalt[:], s2cMat[32:36])

	// Nothing past the handshake has been read from raw yet (handshake
	// frames are read exactly), so reading ahead from here loses nothing.
	sc := &SecureConn{raw: raw, peer: peer, rRaw: bufio.NewReaderSize(raw, 8<<10)}
	if isClient {
		sc.wAEAD, sc.wSalt = c2sAEAD, c2sSalt
		sc.rAEAD, sc.rSalt = s2cAEAD, s2cSalt
	} else {
		sc.wAEAD, sc.wSalt = s2cAEAD, s2cSalt
		sc.rAEAD, sc.rSalt = c2sAEAD, c2sSalt
	}
	return sc, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func sealHandshake(aead cipher.AEAD, seq uint64, plain, ad []byte) []byte {
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:], seq)
	return aead.Seal(nil, nonce[:], plain, ad)
}

func openHandshake(aead cipher.AEAD, seq uint64, ct, ad []byte) ([]byte, error) {
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:], seq)
	return aead.Open(nil, nonce[:], ct, ad)
}

// Read decrypts data from the peer.
func (c *SecureConn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()

	if len(c.rBuf) > 0 {
		n := copy(p, c.rBuf)
		c.rBuf = c.rBuf[n:]
		return n, nil
	}
	var hdr [4]byte
	if _, err := io.ReadFull(c.rRaw, hdr[:]); err != nil {
		return 0, err
	}
	size := binary.BigEndian.Uint32(hdr[:])
	if size > uint32(maxDataFrame) {
		return 0, fmt.Errorf("frame length %d exceeds limit %d", size, maxDataFrame)
	}
	// The previous frame is used up (rBuf is empty): its buffer is free.
	ct := c.rMem
	if int(size) > cap(ct) {
		ct = make([]byte, size)
		if size <= frameReuse {
			c.rMem = ct
		}
	}
	ct = ct[:size]
	if _, err := io.ReadFull(c.rRaw, ct); err != nil {
		// The length came in, so the stream ended inside a frame: it was cut
		// short, not closed (same as readRawFrame).
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return 0, err
	}
	var nonce [12]byte
	copy(nonce[:4], c.rSalt[:])
	binary.BigEndian.PutUint64(nonce[4:], c.rSeq)
	plain, err := c.rAEAD.Open(ct[:0], nonce[:], ct, nil)
	if err != nil {
		return 0, fmt.Errorf("e2ee decrypt frame %d: %w", c.rSeq, err)
	}
	c.rSeq++
	n := copy(p, plain)
	c.rBuf = plain[n:]
	return n, nil
}

// Write encrypts and frames p for the peer.
func (c *SecureConn) Write(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > maxChunkSize {
			chunk = p[:maxChunkSize]
		}
		var nonce [12]byte
		copy(nonce[:4], c.wSalt[:])
		binary.BigEndian.PutUint64(nonce[4:], c.wSeq)
		// Header and ciphertext go out in one write: one segment, not
		// two, per frame on the socket. Same bytes as writeRawFrame.
		if need := 4 + len(chunk) + c.wAEAD.Overhead(); cap(c.wMem) < need {
			c.wMem = make([]byte, 0, max(need, min(frameReuse, 4+maxChunkSize+c.wAEAD.Overhead())))
		}
		frame := c.wAEAD.Seal(c.wMem[:4], nonce[:], chunk, nil)
		binary.BigEndian.PutUint32(frame[:4], uint32(len(frame)-4))
		// The nonce is consumed as soon as it has been used to seal, even if
		// the frame never fully reaches the wire: a partially written frame
		// already leaks ciphertext, so retrying with the same (key, nonce)
		// would be catastrophic nonce reuse.
		c.wSeq++
		if _, err := c.raw.Write(frame); err != nil {
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

// Close closes the underlying transport stream immediately without waiting on
// a blocked writer, so stalled peers can always be disconnected cleanly.
func (c *SecureConn) Close() error {
	c.closed.Store(true)
	return c.raw.Close()
}

func writeRawFrame(w io.Writer, payload []byte) error {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readRawFrame(r io.Reader, maxLen int) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	// Compare in 64 bits: on 32-bit platforms int(n) wraps negative for
	// n >= 2^31 and would bypass the limit.
	if maxLen < 0 || uint64(n) > uint64(maxLen) {
		return nil, fmt.Errorf("frame length %d exceeds limit %d", n, maxLen)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		// The length came in, so the stream ended inside a frame: it was cut
		// short, not closed. Only an end between frames reads as io.EOF.
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return buf, nil
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
