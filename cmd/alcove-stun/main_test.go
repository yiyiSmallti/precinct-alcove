package main

import (
	"encoding/hex"
	"net/netip"
	"testing"
)

func TestBinding(t *testing.T) {
	src := netip.MustParseAddrPort("192.0.2.1:32853")
	req, _ := hex.DecodeString("000100002112a442b7e7a701bc34d686fa87dfae")
	if got := hex.EncodeToString(binding(req, src)); got != "0101000c2112a442b7e7a701bc34d686fa87dfae002000080001a147e112a643" {
		t.Fatal(got)
	}
	for _, b := range [][]byte{nil, req[:19], append(req, 1), make([]byte, 20), append([]byte{1}, req[1:]...)} {
		if binding(b, src) != nil {
			t.Fatal("accepted invalid binding")
		}
	}
	var l limiter
	for i := 0; i < 33; i++ {
		if l.allow(src.Addr(), 1) != (i < 32) {
			t.Fatal("source limit")
		}
	}
	if !l.allow(src.Addr(), 2) {
		t.Fatal("window")
	}
}
