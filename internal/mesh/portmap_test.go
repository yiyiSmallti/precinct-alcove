package mesh

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestNATPMPCodec(t *testing.T) {
	req := encodeNATPMPMapRequest(1, 29443, 29443, 3600)
	if len(req) != 12 || req[0] != 0 || req[1] != 1 {
		t.Fatalf("bad req header: %x", req)
	}
	if got := binary.BigEndian.Uint16(req[4:6]); got != 29443 {
		t.Fatalf("intPort = %d", got)
	}
	if got := binary.BigEndian.Uint32(req[8:12]); got != 3600 {
		t.Fatalf("lifetime = %d", got)
	}

	extResp := []byte{0, 128, 0, 0, 0, 0, 0, 1, 116, 178, 11, 227}
	ip, err := parseNATPMPExternalAddr(extResp)
	if err != nil || ip != netip.MustParseAddr("116.178.11.227") {
		t.Fatalf("extIP = %v, err = %v", ip, err)
	}

	mapResp := make([]byte, 16)
	mapResp[1] = 129
	binary.BigEndian.PutUint16(mapResp[8:10], 29443)
	binary.BigEndian.PutUint16(mapResp[10:12], 29443)
	port, err := parseNATPMPMapResponse(mapResp, 1)
	if err != nil || port != 29443 {
		t.Fatalf("mapPort = %d, err = %v", port, err)
	}
}

func TestUPnPParsers(t *testing.T) {
	ssdp := "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nLocation: http://192.168.1.1:5000/rootDesc.xml\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n\r\n"
	if got := parseSSDPLocation(ssdp); got != "http://192.168.1.1:5000/rootDesc.xml" {
		t.Fatalf("location = %q", got)
	}

	desc := `<?xml version="1.0"?>
<root><device><deviceList><device><deviceList><device>
  <serviceList><service>
    <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
    <controlURL>/ctl/IPConn</controlURL>
  </service></serviceList>
</device></deviceList></device></deviceList></device></root>`
	ctrl, svc, err := parseUPnPControlURL("http://192.168.1.1:5000/rootDesc.xml", []byte(desc))
	if err != nil || ctrl != "http://192.168.1.1:5000/ctl/IPConn" || svc != "urn:schemas-upnp-org:service:WANIPConnection:1" {
		t.Fatalf("ctrl=%q svc=%q err=%v", ctrl, svc, err)
	}

	soap := `<s:Envelope><s:Body><u:GetExternalIPAddressResponse><NewExternalIPAddress>116.178.11.227</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`
	ip, err := parseUPnPExternalIP([]byte(soap))
	if err != nil || ip != netip.MustParseAddr("116.178.11.227") {
		t.Fatalf("extIP = %v err = %v", ip, err)
	}
}

func TestScreenDirectOnlyGuard(t *testing.T) {
	for _, m := range []string{MethodScreenList, MethodScreenStart, MethodScreenStop, MethodScreenKeyframe, MethodScreenInput} {
		if !IsDirectOnlyMethod(m) {
			t.Fatalf("expected %s to be direct-only", m)
		}
	}
	if IsDirectOnlyMethod(MethodSnapshot) {
		t.Fatal("snapshot should not be direct-only")
	}
}
