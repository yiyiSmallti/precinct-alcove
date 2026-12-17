package main

import (
	"os"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/hostlink"
)

func sshPrompt() bool {
	handled, err := hostlink.RunAskpass()
	if err != nil {
		os.Exit(1)
	}
	return handled
}
