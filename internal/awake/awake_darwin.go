package awake

import (
	"log"
	"os"
	"os/exec"
	"strconv"
)

// hold runs caffeinate -i for as long as Alcove lives (-w), until released.
func hold() release {
	cmd := exec.Command("/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		log.Printf("keep awake: %v", err)
		return func() {}
	}
	go cmd.Wait()
	return func() { cmd.Process.Kill() }
}
