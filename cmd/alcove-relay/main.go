// Command alcove-relay runs a standalone zero-knowledge blind relay for Alcove
// multi-device E2EE connections. It never sees plaintext traffic or session keys.
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
)

func main() {
	listen := flag.String("listen", ":9443", "TCP address to listen on")
	flag.Parse()

	srv := relay.NewServer()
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
