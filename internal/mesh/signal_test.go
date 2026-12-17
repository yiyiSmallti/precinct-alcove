package mesh

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/netip"
	"testing"
	"time"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The test vectors of services/signal/PROTOCOL.md §10: the Go client must
// derive, sign, MAC and seal exactly as the service and the Swift client.
func TestSignalVectors(t *testing.T) {
	seed := mustHex(t, "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20")
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	if got := hex.EncodeToString(pub); got != "79b5562e8fe654f94078b112e8a98ba7901f853ae695bed7e0e3910bad049664" {
		t.Fatalf("pub %s", got)
	}
	k := deriveDesktopSignalKeys(priv)
	check := func(name, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	check("rid", k.rid, "45bddbe59a62759eb793529c824578ad433a2d76bf89bb3b8b65e27b9cdc4859")
	check("authKey", hex.EncodeToString(k.authKey), "cfaa62b0983398fce8ef824df28a0dd02526bfe30bc586986b521230a8f24bc1")
	check("sealKey", hex.EncodeToString(k.sealKey), "95717c0db647c83fbe8c37526790d429585b025cba7c3ee5b83b9c622b6c233b")
	check("sigKey", hex.EncodeToString(k.sign.Public().(ed25519.PublicKey)), "dd6ec33f159c6d6c550171d671a07921d702c2d231a710ce0c7a0fbbfdd46d1d")

	nonce := bytes.Repeat([]byte{0xaa}, 32)
	sid := bytes.Repeat([]byte{0x55}, 16)
	check("register sig", hex.EncodeToString(k.registerSig(nonce)),
		"297de340227e657bd9b72cd3f763d22575035bc1e18d0b3dba2a26e5cbff56e0"+
			"1fe19f176131568e956bf94d3f7d33a605a1eb3014672a9c770d9c308abe0204")
	// The phone's derivation from the public key alone agrees.
	pk := deriveSignalKeys(pub)
	check("phone rid", pk.rid, k.rid)
	check("punch proof", hex.EncodeToString(pk.punchProof(nonce, sid)),
		"145f8ef4c9932b02fa6bea81054ac3ae8f982efe3a7ea1d2ed19f7c0caff80a4")

	list := candidateList{V: 1, TS: 1765324800, Addrs: []string{"203.0.113.7:41641", "[2001:db8::7]:41641", "192.168.1.20:41641"}}
	sealed, err := pk.seal(sealOffer, sid, list, bytes.Repeat([]byte{0x0c}, 12))
	if err != nil {
		t.Fatal(err)
	}
	check("offer sealed", base64.StdEncoding.EncodeToString(sealed),
		"DAwMDAwMDAwMDAwMT/H3wYMVXIlFbL83SknhMMlZ2p+I0ERYS2wk0iedz3CCJeDgfm5XSkA3M22+INT0TnH6SIu0y9YluDaRUosr4C8/2NETjLgtX7/3TE50j46+PsBfaWTeNOGpnHILg1MlT/orz7SUA6OiDT4cxPLiVg==")

	// The desktop opens it at the time it was made, and only as an offer.
	got, addrs, err := k.open(sealOffer, sid, sealed, time.Unix(1765324800+30, 0))
	if err != nil || len(addrs) != 3 || got.Addrs[1] != "[2001:db8::7]:41641" {
		t.Fatalf("open: %v %v %+v", err, addrs, got)
	}
	if _, _, err := k.open(sealAnswer, sid, sealed, time.Unix(1765324800, 0)); err == nil {
		t.Error("an offer opened as an answer")
	}
	if _, _, err := k.open(sealOffer, bytes.Repeat([]byte{0x56}, 16), sealed, time.Unix(1765324800, 0)); err == nil {
		t.Error("an offer opened under another sid")
	}
	if _, _, err := k.open(sealOffer, sid, sealed, time.Unix(1765324800+121, 0)); err == nil {
		t.Error("a stale offer opened")
	}
	other := deriveSignalKeys(invPub(invKey(t)))
	if _, _, err := other.open(sealOffer, sid, sealed, time.Unix(1765324800, 0)); err == nil {
		t.Error("an offer opened under another desktop's key")
	}
}

func TestSealRejectsTooManyAndBadAddrs(t *testing.T) {
	k := deriveSignalKeys(invPub(invKey(t)))
	sid := bytes.Repeat([]byte{1}, 16)
	now := time.Now()
	nine := make([]string, 9)
	for i := range nine {
		nine[i] = "198.51.100.1:1000"
	}
	s, _ := k.seal(sealOffer, sid, candidateList{V: 1, TS: now.Unix(), Addrs: nine}, nil)
	if _, _, err := k.open(sealOffer, sid, s, now); !errors.Is(err, errBadSealed) {
		t.Errorf("nine addresses: %v", err)
	}
	s, _ = k.seal(sealOffer, sid, candidateList{V: 1, TS: now.Unix(), Addrs: []string{
		"0.0.0.0:1", "224.0.0.1:5", "255.255.255.255:9", "[ff02::1]:3", "198.51.100.1:0", "nonsense", "[fe80::1%en0]:7", "198.51.100.2:443",
	}}, nil)
	_, addrs, err := k.open(sealOffer, sid, s, now)
	if err != nil || len(addrs) != 1 || addrs[0].String() != "198.51.100.2:443" {
		t.Errorf("filtered = %v, %v", addrs, err)
	}
}

func TestSignalEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"wss://signal.precinct.cloud": "wss://signal.precinct.cloud/v1/phone?rid=r",
		"https://signal.example.com/": "wss://signal.example.com/v1/phone?rid=r",
		"ws://127.0.0.1:8787":         "ws://127.0.0.1:8787/v1/phone?rid=r",
		"signal.example.com":          "wss://signal.example.com/v1/phone?rid=r",
	} {
		if got := signalEndpoint(in, "phone", "r"); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
	for s, ok := range map[string]bool{
		"wss://signal.precinct.cloud": true, "http://localhost:8787": true, "": false,
		"signal.example.com": false, "wss://": false, "wss://a b": false, "ftp://x": false, "wss://x?rid=1": false,
	} {
		if ValidSignalURL(s) != ok {
			t.Errorf("ValidSignalURL(%q) = %v", s, !ok)
		}
	}
}

func TestSTUNParse(t *testing.T) {
	req, txid := stunRequest()
	if !isSTUN(req) || binary.BigEndian.Uint16(req) != stunBindingRequest {
		t.Fatal("request is not a STUN binding request")
	}
	for _, want := range []string{"203.0.113.9:40000", "[2001:db8::42]:51820"} {
		ap := netip.MustParseAddrPort(want)
		gotTx, got, err := parseSTUNResponse(stunResponse(txid, ap))
		if err != nil || gotTx != txid || got != ap {
			t.Errorf("%s: %v %v %v", want, gotTx == txid, got, err)
		}
	}
	if _, _, err := parseSTUNResponse(req); err == nil {
		t.Error("a request parsed as a response")
	}
	if _, _, err := parseSTUNResponse(probePacket(make([]byte, 16))); err == nil {
		t.Error("a probe parsed as STUN")
	}
	if isSTUN(probePacket(make([]byte, 16))) {
		t.Error("a probe looks like STUN")
	}
	// Truncated attribute values do not panic.
	resp := stunResponse(txid, netip.MustParseAddrPort("203.0.113.9:1"))
	for i := range resp {
		_, _, _ = parseSTUNResponse(resp[:i])
	}
}

func TestClassifyPunchFailure(t *testing.T) {
	for _, c := range []struct{ local, remote, want string }{
		{natBlocked, natCone, PunchBlocked},
		{natSymmetric, natCone, PunchSymmetric},
		{natCone, natSymmetric, PunchSymmetric},
		{natCone, natCone, PunchNoAnswer},
		{natUnknown, natBlocked, PunchNoAnswer},
	} {
		if got := classifyPunchFailure(c.local, c.remote, nil).Kind; got != c.want {
			t.Errorf("%s/%s → %s, want %s", c.local, c.remote, got, c.want)
		}
	}
}
