package mesh

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
	"golang.org/x/net/ipv4"
)

// Link-local announcements use a separate key and a fresh nonce each time.
// No account digest, stable device identifier or name travels in the clear.
// Dial only the sender on the receiving network, never an advertised address.
var lanGroup = &net.UDPAddr{IP: net.IPv4(239, 255, 29, 44), Port: 29444}

type lanCard struct {
	ID   string
	Pub  []byte
	Port int
	At   int64
}

func (d *accountDiscovery) lan(m *Manager, addr string) {
	host, port, _ := net.SplitHostPort(addr)
	local := net.ParseIP(host)
	n, _ := strconv.Atoi(port)
	var keys []cipher.AEAD
	for _, secret := range m.groupSecretsNow() {
		block, err := aes.NewCipher(sha256Of(signalLabel("lan-card-v1"), secret))
		if err != nil {
			return
		}
		key, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 || local == nil || n == 0 {
		return
	}
	card := lanCard{ID: m.Identity.ID, Pub: m.PrivateKey.Public().(ed25519.PublicKey), Port: n}
	// Refresh membership after a change of Wi-Fi or a wake from sleep.
	for d.ctx.Err() == nil {
		round, cancel := context.WithTimeout(d.ctx, time.Minute)
		ifaces, err := net.Interfaces()
		if err != nil {
			log.Printf("mesh LAN: %v", err)
		}
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || (iface.Flags&net.FlagLoopback != 0) != local.IsLoopback() || (!local.IsLoopback() && iface.Flags&net.FlagMulticast == 0) {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				v, ok := a.(*net.IPNet)
				if !ok || v.IP.To4() == nil || (!local.IsUnspecified() && !v.IP.Equal(local)) {
					continue
				}
				go d.announce(round, &iface, v, card, keys)
				break
			}
		}
		<-round.Done()
		cancel()
	}
}

func (d *accountDiscovery) announce(ctx context.Context, iface *net.Interface, network *net.IPNet, card lanCard, keys []cipher.AEAD) {
	conn, err := net.ListenMulticastUDP("udp4", iface, lanGroup)
	if err != nil {
		log.Printf("mesh LAN %s: %v", iface.Name, err)
		return
	}
	defer conn.Close()
	// Linux can choose another interface's address as the source even
	// with IP_MULTICAST_IF set. Bind the sender to the advertised subnet
	// so receivers can validate the source and dial the right listener.
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: network.IP})
	if err != nil {
		log.Printf("mesh LAN %s: %v", iface.Name, err)
		return
	}
	defer sender.Close()
	pc := ipv4.NewPacketConn(sender)
	if err = pc.SetMulticastInterface(iface); err == nil {
		err = pc.SetMulticastTTL(1)
	}
	if err == nil {
		err = pc.SetMulticastLoopback(network.IP.IsLoopback())
	}
	if err != nil {
		log.Printf("mesh LAN %s: %v", iface.Name, err)
		return
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var buf [512]byte
	var next time.Time
	for ctx.Err() == nil {
		if time.Now().After(next) {
			card.At = time.Now().Unix()
			plain, err := json.Marshal(card)
			if err != nil {
				return
			}
			if _, err = sender.WriteToUDP(keys[0].Seal(nil, nil, plain, nil), lanGroup); err != nil {
				if ctx.Err() == nil {
					log.Printf("mesh LAN %s: %v", iface.Name, err)
				}
				return
			}
			next = time.Now().Add(10 * time.Second)
			conn.SetReadDeadline(next)
		}
		n, src, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			if e, ok := err.(net.Error); ok && e.Timeout() {
				continue
			}
			return
		}
		if !network.Contains(src.IP) || n == len(buf) {
			continue
		}
		for _, key := range keys {
			plain, err := key.Open(nil, nil, buf[:n], nil)
			if err != nil {
				continue
			}
			var p lanCard
			if json.Unmarshal(plain, &p) != nil || p.ID == "" || p.ID == card.ID || p.Port < 1 || p.Port > 65535 || len(p.Pub) != ed25519.PublicKeySize || time.Since(time.Unix(p.At, 0)).Abs() > time.Minute {
				break
			}
			d.offer(accountTarget{PeerPresence: relay.PeerPresence{DeviceID: p.ID, PublicKey: base64.StdEncoding.EncodeToString(p.Pub), Addrs: []string{net.JoinHostPort(src.IP.String(), strconv.Itoa(p.Port))}}})
			break
		}
	}
}
