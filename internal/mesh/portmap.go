package mesh

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Pure-Go PCP (RFC 6887), UPnP IGD and NAT-PMP (RFC 6886) automatic port mapping for direct
// IPv4 reachability without a relay. Runs over the physical interface when a
// proxy TUN holds the default route.

const (
	portMapLifetime   = 3600 // seconds
	portMapRenewEvery = 20 * time.Minute
	natPMPPort        = 5351
	ssdpAddr          = "239.255.255.250:1900"
)

type portMapper struct {
	mu       sync.Mutex
	external netip.AddrPort
	tcp      netip.AddrPort
	pcp      [2]pcpLease
	proto    string // "pcp", "nat-pmp" or "upnp"
	gateway  netip.Addr
	upnpURL  string
	upnpSvc  string
	localIP  netip.Addr
	intPort  uint16
	extPort  uint16
	cancel   context.CancelFunc
	done     chan struct{}
}

func (pm *portMapper) start(base context.Context, port uint16) {
	if port == 0 {
		return
	}
	pm.mu.Lock()
	if pm.cancel != nil {
		pm.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(base)
	done := make(chan struct{})
	pm.cancel = cancel
	pm.done = done
	pm.intPort = port
	pm.mu.Unlock()

	go func() {
		defer close(done)
		pm.mapOnce(ctx, port)
		t := time.NewTimer(pm.renewAfter())
		defer t.Stop()
		for {
			select {
			case <-t.C:
				pm.mapOnce(ctx, port)
				t.Reset(pm.renewAfter())
			case <-ctx.Done():
				pm.cleanup()
				return
			}
		}
	}()
}

func (pm *portMapper) stop() {
	pm.mu.Lock()
	cancel := pm.cancel
	done := pm.done
	pm.cancel = nil
	pm.done = nil
	pm.mu.Unlock()
	if cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
}

func (pm *portMapper) externalAddr() netip.AddrPort {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if pm.proto == "pcp" && !time.Now().Before(pm.pcp[0].expires) {
		return netip.AddrPort{}
	}
	return pm.external
}
func (pm *portMapper) tcpAddr() netip.AddrPort {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if pm.proto == "pcp" {
		if !time.Now().Before(pm.pcp[1].expires) {
			return netip.AddrPort{}
		}
		return pm.tcp
	}
	return pm.external
}

func (pm *portMapper) status() (netip.AddrPort, string) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	return pm.external, pm.proto
}

func (pm *portMapper) mapOnce(ctx context.Context, port uint16) {
	path := detectNetPath()
	localIP := localPhysicalIPv4(path)
	if !localIP.IsValid() || (path.Tunnel != "" && path.PhysIndex == 0) {
		return
	}
	// Prefer PCP, then fall back to NAT-PMP on the same physical gateway.
	if gw := mappingGateway(path, localIP); gw.IsValid() {
		if pm.mapPCP(ctx, path, gw, localIP, port) {
			return
		}
		if ext, ok := mapNATPMP(ctx, gw, port, portMapLifetime, path); ok {
			pm.mu.Lock()
			prev := pm.external
			pm.external = ext
			pm.proto = "nat-pmp"
			pm.gateway = gw
			pm.localIP = localIP
			pm.extPort = ext.Port()
			pm.mu.Unlock()
			if prev != ext {
				log.Printf("mesh portmap: NAT-PMP mapped %s -> %s:%d", ext, localIP, port)
			}
			return
		}
	}
	// 2. Try UPnP IGD v1/v2.
	if ext, ctrlURL, svcType, ok := mapUPnP(ctx, localIP, port, portMapLifetime, path); ok {
		pm.mu.Lock()
		prev := pm.external
		pm.external = ext
		pm.proto = "upnp"
		pm.upnpURL = ctrlURL
		pm.upnpSvc = svcType
		pm.localIP = localIP
		pm.extPort = ext.Port()
		pm.mu.Unlock()
		if prev != ext {
			log.Printf("mesh portmap: UPnP mapped %s -> %s:%d", ext, localIP, port)
		}
	}
}

func (pm *portMapper) cleanup() {
	pm.mu.Lock()
	proto := pm.proto
	gw := pm.gateway
	ctrlURL := pm.upnpURL
	svc := pm.upnpSvc
	intPort := pm.intPort
	extPort := pm.extPort
	leases, local := pm.pcp, pm.localIP
	pm.pcp = [2]pcpLease{}
	pm.tcp = netip.AddrPort{}
	pm.external = netip.AddrPort{}
	pm.proto = ""
	pm.mu.Unlock()

	if extPort == 0 && proto != "pcp" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	path := detectNetPath()
	switch proto {
	case "pcp":
		if localPhysicalIPv4(path) != local || mappingGateway(path, local) != gw || (path.Tunnel != "" && path.PhysIndex == 0) {
			return
		}
		for _, l := range leases {
			if l.external.IsValid() {
				_, _ = natPMPExchange(ctx, gw, l.request(local, 0), path)
			}
		}
	case "nat-pmp":
		if gw.IsValid() {
			_, _ = mapNATPMP(ctx, gw, intPort, 0, path)
		}
	case "upnp":
		if ctrlURL != "" && svc != "" {
			_ = upnpDeletePortMapping(ctx, ctrlURL, svc, extPort, "TCP", path)
			_ = upnpDeletePortMapping(ctx, ctrlURL, svc, extPort, "UDP", path)
		}
	}
}

func localPhysicalIPv4(path netPath) netip.Addr {
	only := 0
	if path.Tunnel != "" && path.PhysIndex != 0 {
		only = path.PhysIndex
	}
	v4, _ := interfaceAddrs(only)
	for _, ip := range v4 {
		if ip.Is4() && ip.IsPrivate() {
			return ip
		}
	}
	if len(v4) > 0 {
		return v4[0]
	}
	return netip.Addr{}
}

// guessGateway returns the .1 address in localIP's /24 subnet as a simple
// cross-platform fallback for NAT-PMP (most home routers are x.y.z.1).
func guessGateway(localIP netip.Addr) netip.Addr {
	if !localIP.Is4() || !localIP.IsPrivate() {
		return netip.Addr{}
	}
	b := localIP.As4()
	if b[3] == 1 {
		return netip.Addr{}
	}
	return netip.AddrFrom4([4]byte{b[0], b[1], b[2], 1})
}

// --- NAT-PMP (RFC 6886) ---

func encodeNATPMPMapRequest(opcode byte, intPort, extPort uint16, lifetime uint32) []byte {
	b := make([]byte, 12)
	b[0] = 0 // version 0
	b[1] = opcode
	binary.BigEndian.PutUint16(b[4:6], intPort)
	binary.BigEndian.PutUint16(b[6:8], extPort)
	binary.BigEndian.PutUint32(b[8:12], lifetime)
	return b
}

func parseNATPMPExternalAddr(resp []byte) (netip.Addr, error) {
	if len(resp) < 12 || resp[0] != 0 || resp[1] != 128 {
		return netip.Addr{}, errors.New("bad NAT-PMP external address response")
	}
	if code := binary.BigEndian.Uint16(resp[2:4]); code != 0 {
		return netip.Addr{}, fmt.Errorf("NAT-PMP error %d", code)
	}
	return netip.AddrFrom4([4]byte{resp[8], resp[9], resp[10], resp[11]}), nil
}

func parseNATPMPMapResponse(resp []byte, wantOpcode byte) (extPort uint16, err error) {
	if len(resp) < 16 || resp[0] != 0 || resp[1] != 128+wantOpcode {
		return 0, errors.New("bad NAT-PMP map response")
	}
	if code := binary.BigEndian.Uint16(resp[2:4]); code != 0 {
		return 0, fmt.Errorf("NAT-PMP map error %d", code)
	}
	return binary.BigEndian.Uint16(resp[10:12]), nil
}

func natPMPExchange(ctx context.Context, gw netip.Addr, req []byte, path netPath) ([]byte, error) {
	d := net.Dialer{Control: path.bindControl(), Timeout: 1200 * time.Millisecond}
	conn, err := d.DialContext(ctx, "udp4", net.JoinHostPort(gw.String(), fmt.Sprintf("%d", natPMPPort)))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(1200 * time.Millisecond))
	if _, err := conn.Write(req); err != nil {
		return nil, err
	}
	buf := make([]byte, 1100)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

func mapNATPMP(ctx context.Context, gw netip.Addr, port uint16, lifetime uint32, path netPath) (netip.AddrPort, bool) {
	// 1. Query external IPv4.
	extResp, err := natPMPExchange(ctx, gw, []byte{0, 0}, path)
	if err != nil {
		return netip.AddrPort{}, false
	}
	extIP, err := parseNATPMPExternalAddr(extResp)
	if err != nil || !isPublicIPv4(extIP) {
		return netip.AddrPort{}, false
	}
	// 2. Map UDP (opcode 1) and TCP (opcode 2).
	udpResp, err := natPMPExchange(ctx, gw, encodeNATPMPMapRequest(1, port, port, lifetime), path)
	if err != nil {
		return netip.AddrPort{}, false
	}
	extPort, err := parseNATPMPMapResponse(udpResp, 1)
	if err != nil || (lifetime > 0 && extPort == 0) {
		return netip.AddrPort{}, false
	}
	_, _ = natPMPExchange(ctx, gw, encodeNATPMPMapRequest(2, port, extPort, lifetime), path)
	if lifetime == 0 {
		return netip.AddrPort{}, true
	}
	return netip.AddrPortFrom(extIP, extPort), true
}

// --- UPnP IGD v1/v2 ---

func mapUPnP(ctx context.Context, localIP netip.Addr, port uint16, lifetime uint32, path netPath) (netip.AddrPort, string, string, bool) {
	loc, err := ssdpDiscoverIGD(ctx, path)
	if err != nil || loc == "" {
		return netip.AddrPort{}, "", "", false
	}
	ctrlURL, svcType, err := upnpFindControlURL(ctx, loc, path)
	if err != nil {
		return netip.AddrPort{}, "", "", false
	}
	extIP, err := upnpGetExternalIP(ctx, ctrlURL, svcType, path)
	if err != nil || !isPublicIPv4(extIP) {
		return netip.AddrPort{}, "", "", false
	}
	if err := upnpAddPortMapping(ctx, ctrlURL, svcType, localIP, port, port, "UDP", lifetime, path); err != nil {
		return netip.AddrPort{}, "", "", false
	}
	_ = upnpAddPortMapping(ctx, ctrlURL, svcType, localIP, port, port, "TCP", lifetime, path)
	return netip.AddrPortFrom(extIP, port), ctrlURL, svcType, true
}

func ssdpDiscoverIGD(ctx context.Context, path netPath) (string, error) {
	lc := net.ListenConfig{Control: path.bindControl()}
	pc, err := lc.ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return "", err
	}
	defer pc.Close()
	_ = pc.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	dst, err := net.ResolveUDPAddr("udp4", ssdpAddr)
	if err != nil {
		return "", err
	}
	for _, st := range []string{
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
		"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
	} {
		req := fmt.Sprintf("M-SEARCH * HTTP/1.1\r\nHOST: %s\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: %s\r\n\r\n", ssdpAddr, st)
		_, _ = pc.WriteTo([]byte(req), dst)
	}
	buf := make([]byte, 2048)
	for {
		n, _, err := pc.ReadFrom(buf)
		if err != nil {
			return "", err
		}
		if loc := parseSSDPLocation(string(buf[:n])); loc != "" {
			return loc, nil
		}
	}
}

func parseSSDPLocation(resp string) string {
	for _, line := range strings.Split(resp, "\n") {
		line = strings.TrimSpace(line)
		if len(line) > 9 && strings.EqualFold(line[:9], "location:") {
			return strings.TrimSpace(line[9:])
		}
	}
	return ""
}

func directHTTPClient(path netPath) *http.Client {
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Control: path.bindControl(),
			Timeout: 2 * time.Second,
		}).DialContext,
	}
	return &http.Client{Transport: tr, Timeout: 3 * time.Second}
}

type upnpRootXML struct {
	Device upnpDeviceXML `xml:"device"`
}

type upnpDeviceXML struct {
	ServiceList []upnpServiceXML `xml:"serviceList>service"`
	DeviceList  []upnpDeviceXML  `xml:"deviceList>device"`
}

type upnpServiceXML struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

func findWANService(d upnpDeviceXML) (ctrlURL, svcType string, ok bool) {
	for _, s := range d.ServiceList {
		switch s.ServiceType {
		case "urn:schemas-upnp-org:service:WANIPConnection:1",
			"urn:schemas-upnp-org:service:WANIPConnection:2",
			"urn:schemas-upnp-org:service:WANPPPConnection:1":
			return s.ControlURL, s.ServiceType, true
		}
	}
	for _, sub := range d.DeviceList {
		if u, t, ok := findWANService(sub); ok {
			return u, t, true
		}
	}
	return "", "", false
}

func upnpFindControlURL(ctx context.Context, location string, path netPath) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := directHTTPClient(path).Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil {
		return "", "", err
	}
	return parseUPnPControlURL(location, body)
}

func parseUPnPControlURL(baseLocation string, xmlBody []byte) (string, string, error) {
	var root upnpRootXML
	if err := xml.Unmarshal(xmlBody, &root); err != nil {
		return "", "", err
	}
	ctrl, svc, ok := findWANService(root.Device)
	if !ok || ctrl == "" {
		return "", "", errors.New("no WANIPConnection/WANPPPConnection service")
	}
	base, err := url.Parse(baseLocation)
	if err != nil {
		return "", "", err
	}
	rel, err := url.Parse(ctrl)
	if err != nil {
		return "", "", err
	}
	return base.ResolveReference(rel).String(), svc, nil
}

func upnpSOAP(ctx context.Context, ctrlURL, svcType, action, bodyXML string, path netPath) ([]byte, error) {
	env := fmt.Sprintf(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
<s:Body><u:%s xmlns:u="%s">%s</u:%s></s:Body>
</s:Envelope>`, action, svcType, bodyXML, action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ctrlURL, bytes.NewBufferString(env))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", fmt.Sprintf(`"%s#%s"`, svcType, action))
	resp, err := directHTTPClient(path).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("UPnP %s HTTP %d", action, resp.StatusCode)
	}
	return out, nil
}

func upnpGetExternalIP(ctx context.Context, ctrlURL, svcType string, path netPath) (netip.Addr, error) {
	out, err := upnpSOAP(ctx, ctrlURL, svcType, "GetExternalIPAddress", "", path)
	if err != nil {
		return netip.Addr{}, err
	}
	return parseUPnPExternalIP(out)
}

func parseUPnPExternalIP(soapResp []byte) (netip.Addr, error) {
	s := string(soapResp)
	start := strings.Index(s, "<NewExternalIPAddress>")
	end := strings.Index(s, "</NewExternalIPAddress>")
	if start < 0 || end <= start {
		return netip.Addr{}, errors.New("missing NewExternalIPAddress")
	}
	return netip.ParseAddr(strings.TrimSpace(s[start+len("<NewExternalIPAddress>") : end]))
}

func upnpAddPortMapping(ctx context.Context, ctrlURL, svcType string, localIP netip.Addr, intPort, extPort uint16, proto string, lifetime uint32, path netPath) error {
	body := fmt.Sprintf(
		"<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>%s</NewProtocol><NewInternalPort>%d</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewEnabled>1</NewEnabled><NewPortMappingDescription>Alcove</NewPortMappingDescription><NewLeaseDuration>%d</NewLeaseDuration>",
		extPort, proto, intPort, localIP.String(), lifetime,
	)
	_, err := upnpSOAP(ctx, ctrlURL, svcType, "AddPortMapping", body, path)
	return err
}

func upnpDeletePortMapping(ctx context.Context, ctrlURL, svcType string, extPort uint16, proto string, path netPath) error {
	body := fmt.Sprintf(
		"<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>%s</NewProtocol>",
		extPort, proto,
	)
	_, err := upnpSOAP(ctx, ctrlURL, svcType, "DeletePortMapping", body, path)
	return err
}
