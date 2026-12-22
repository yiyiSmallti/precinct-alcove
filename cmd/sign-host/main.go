// Command sign-host signs Linux host packages for a release: it writes
// <package>.sig next to each, with the update key in
// MYGO_UPDATER_PRIVATE_KEY (installer/build-linux-host.sh).
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/hostlink"
)

func main() {
	log.SetFlags(0)
	key, err := hostlink.ReleaseSigner(os.Getenv("MYGO_UPDATER_PRIVATE_KEY"))
	if err != nil {
		log.Fatal("sign-host: ", err)
	}
	for _, path := range os.Args[1:] {
		f, err := os.Open(path)
		if err != nil {
			log.Fatal("sign-host: ", err)
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err == nil {
			a := hostlink.Asset{Name: filepath.Base(path), Sum: hex.EncodeToString(h.Sum(nil))}
			err = os.WriteFile(path+".sig", []byte(hostlink.SignAsset(key, a)), 0o644)
		}
		if err != nil {
			log.Fatal("sign-host: ", err)
		}
	}
}
