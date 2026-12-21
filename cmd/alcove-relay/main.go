// Command alcove-relay runs a standalone zero-knowledge blind relay for Alcove
// multi-device E2EE connections. It never sees plaintext traffic or session keys.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"flag"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
)

func main() {
	listen := flag.String("listen", ":9443", "TCP address to listen on")
	screenHost := flag.String("screen-host-key-file", "", "only accept one-use screen sessions signed by this desktop (base64 public key file)")
	flag.Parse()

	srv := relay.NewServer()
	if *screenHost != "" {
		raw, err := os.ReadFile(*screenHost)
		if err != nil {
			log.Fatal(err)
		}
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(key) != ed25519.PublicKeySize {
			log.Fatal("invalid screen host public key")
		}
		srv = relay.NewScreenServer(key)
		log.Print("screen-only mode")
	}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		log.Println("alcove-relay shutting down")
		_ = srv.Close()
	}()

	log.Printf("alcove-relay listening on %s (blind E2EE forwarding)", *listen)
	if err := srv.ListenAndServe(*listen); err != nil {
		log.Fatal(err)
	}
}
