package mesh

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/netip"
)

// A minimal RFC 5389 STUN client: one Binding request, the XOR-MAPPED-
// ADDRESS (or MAPPED-ADDRESS) of the answer. Enough to learn the external
// address of the punch socket; no authentication, no other attributes.

const (
	stunMagic           = 0x2112A442
	stunBindingRequest  = 0x0001
	stunBindingSuccess  = 0x0101
	stunAttrMapped      = 0x0001
	stunAttrXORMapped   = 0x0020
	stunHeaderSize      = 20
	stunTransactionSize = 12
)

// stunRequest returns a Binding request and its transaction id.
func stunRequest() ([]byte, [stunTransactionSize]byte) {
	var txid [stunTransactionSize]byte
	_, _ = rand.Read(txid[:])
	b := make([]byte, stunHeaderSize)
	binary.BigEndian.PutUint16(b[0:], stunBindingRequest)
	binary.BigEndian.PutUint16(b[2:], 0)
	binary.BigEndian.PutUint32(b[4:], stunMagic)
	copy(b[8:], txid[:])
	return b, txid
}

// isSTUN reports whether a packet looks like a STUN message (RFC 5389 §6:
// the top two bits zero and the magic cookie in place).
func isSTUN(b []byte) bool {
	return len(b) >= stunHeaderSize && b[0]&0xC0 == 0 && binary.BigEndian.Uint32(b[4:]) == stunMagic
}

var errSTUN = errors.New("not a STUN binding success")

// parseSTUNResponse returns the transaction id and the mapped address of a
// Binding success response.
func parseSTUNResponse(b []byte) ([stunTransactionSize]byte, netip.AddrPort, error) {
	var txid [stunTransactionSize]byte
	if !isSTUN(b) || binary.BigEndian.Uint16(b[0:]) != stunBindingSuccess {
		return txid, netip.AddrPort{}, errSTUN
	}
	n := int(binary.BigEndian.Uint16(b[2:]))
	if stunHeaderSize+n > len(b) {
		return txid, netip.AddrPort{}, errSTUN
	}
	copy(txid[:], b[8:20])
	attrs := b[stunHeaderSize : stunHeaderSize+n]
	var mapped netip.AddrPort
	for len(attrs) >= 4 {
		typ := binary.BigEndian.Uint16(attrs[0:])
		l := int(binary.BigEndian.Uint16(attrs[2:]))
		if 4+l > len(attrs) {
			break
		}
		v := attrs[4 : 4+l]
		switch typ {
		case stunAttrXORMapped:
			if ap, ok := stunAddr(v, true, b[4:20]); ok {
				return txid, ap, nil
			}
		case stunAttrMapped:
			if ap, ok := stunAddr(v, false, nil); ok {
				mapped = ap
			}
		}
		// Attributes are padded to four bytes.
		adv := 4 + (l+3)&^3
		if adv > len(attrs) {
			break
		}
		attrs = attrs[adv:]
	}
	if mapped.IsValid() {
		return txid, mapped, nil
	}
	return txid, netip.AddrPort{}, errSTUN
}

// stunAddr decodes a (XOR-)MAPPED-ADDRESS value. xorKey is the magic cookie
// followed by the transaction id.
func stunAddr(v []byte, xor bool, xorKey []byte) (netip.AddrPort, bool) {
	if len(v) < 4 {
		return netip.AddrPort{}, false
	}
	port := binary.BigEndian.Uint16(v[2:])
	if xor {
		port ^= uint16(stunMagic >> 16)
	}
	switch v[1] {
	case 0x01:
		if len(v) < 8 {
			return netip.AddrPort{}, false
		}
		var a [4]byte
		copy(a[:], v[4:8])
		if xor {
			for i := range a {
				a[i] ^= xorKey[i]
			}
		}
		return netip.AddrPortFrom(netip.AddrFrom4(a), port), true
	case 0x02:
		if len(v) < 20 {
			return netip.AddrPort{}, false
		}
		var a [16]byte
		copy(a[:], v[4:20])
		if xor {
			for i := range a {
				a[i] ^= xorKey[i]
			}
		}
		return netip.AddrPortFrom(netip.AddrFrom16(a), port), true
	}
	return netip.AddrPort{}, false
}
