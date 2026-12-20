package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/cli"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

// runCLI is `alcove <组> <动作>`: it opens no window and returns the exit
// code. The Alcove that runs does the work.
func runCLI(args []string) int {
	attachConsole()
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	data, err := paths.DataDir()
	if err != nil {
		return fail(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fail(err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	if v := mygo.App.Version(); v != "" {
		Version = v
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cli.Main(ctx, &cli.Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv,
		Cwd: cwd, Data: data, Exe: exe, Version: Version, Keepalive: 15 * time.Second}, args)
}
