package mesh

import (
	"encoding/binary"
	"net/netip"
)

// stunResponse builds a Binding success carrying mapped as XOR-MAPPED-
// ADDRESS (tests, and the fake STUN server of the e2e test).
func stunResponse(txid [stunTransactionSize]byte, mapped netip.AddrPort) []byte {
	ip := mapped.Addr().Unmap()
	var addr []byte
	family := byte(0x01)
	if ip.Is4() {
		a := ip.As4()
		addr = a[:]
	} else {
		a := ip.As16()
		addr = a[:]
		family = 0x02
	}
	key := make([]byte, 16)
	binary.BigEndian.PutUint32(key, stunMagic)
	copy(key[4:], txid[:])
	val := make([]byte, 4+len(addr))
	val[1] = family
	binary.BigEndian.PutUint16(val[2:], mapped.Port()^uint16(stunMagic>>16))
	for i := range addr {
		val[4+i] = addr[i] ^ key[i]
	}
	b := make([]byte, stunHeaderSize, stunHeaderSize+4+len(val))
	binary.BigEndian.PutUint16(b[0:], stunBindingSuccess)
	binary.BigEndian.PutUint16(b[2:], uint16(4+len(val)))
	binary.BigEndian.PutUint32(b[4:], stunMagic)
	copy(b[8:], txid[:])
	attr := make([]byte, 4)
	binary.BigEndian.PutUint16(attr[0:], stunAttrXORMapped)
	binary.BigEndian.PutUint16(attr[2:], uint16(len(val)))
	return append(append(b, attr...), val...)
}
