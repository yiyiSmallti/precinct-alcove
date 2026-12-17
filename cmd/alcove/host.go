package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

// runHost is `alcove --host` (ADR 0017 第 2 期, ADR 0019 决定 3): Alcove
// without a window, for a computer without a desktop such as a Linux
// development machine. It keeps the plugins' sidecars, the runtimes and the
// multi-device channel running until it is stopped (SIGINT, SIGTERM); paired
// phones and desktops control it, answer its approvals and questions, and
// give it tasks. Nothing asks on this computer: a plugin's task.start that
// needs the user's confirmation is refused.
//
// Its secrets (the device key, model keys) are files in <data>/host/secrets,
// readable by the user alone: there is no credential store to unlock.
// Its runtime is runtime/ beside the executable unless ALCOVE_NODE,
// ALCOVE_INDEX and ALCOVE_RUNTIME_MODULES say otherwise. It holds the data
// directory's host lock; a window started meanwhile says so and exits.
func runHost(parent context.Context, quiet, managed bool) error {
	data, err := paths.DataDir()
	if err != nil {
		return err
	}
	setupLogs(paths.Layout{Root: data}.Logs())
	unlock, err := lockHost(data)
	if err != nil {
		return err
	}
	defer unlock()
	log.Printf("alcove %s starting without a window (--host)", Version)
	// The packaged version and runtime, as the window reads them.
	if v := mygo.App.Version(); v != "" {
		Version = v
	}
	nodeDir, rt := bundledRuntime()
	if !exists(rt) {
		// A bare binary: runtime/ beside it.
		exe, _ := os.Executable()
		nodeDir = filepath.Join(filepath.Dir(exe), "runtime")
		rt = nodeDir
	}
	node := "node"
	if runtime.GOOS == "windows" {
		node = "node.exe"
	}
	cfg := app.Config{
		DataDir: data,
		// No credential store to unlock without a desktop session.
		Secrets:           credentials.FileSecrets{Dir: filepath.Join(data, "host", "secrets")},
		AlcoveVersion:     strings.TrimSuffix(Version, "-dev"),
		Node:              env("ALCOVE_NODE", filepath.Join(nodeDir, node)),
		IndexBin:          env("ALCOVE_INDEX", filepath.Join(rt, "index", "bin.js")),
		RuntimeModules:    env("ALCOVE_RUNTIME_MODULES", filepath.Join(rt, "node_modules")),
		LayerFS:           env("ALCOVE_LAYERFS", filepath.Join(rt, "layerfs", "layerfs")),
		DetectLocalAgents: true,
	}
	if managed {
		cfg.MeshListenAddr = "-"
	}
	if home, err := os.UserHomeDir(); err == nil {
		cfg.ScratchDir = filepath.Join(home, "Alcove")
	}
	if cfg.TrustedKeys, cfg.AllowUnsigned, err = trust(Version, os.Getenv); err != nil {
		return err
	}
	cfg.Preinstall, _ = filepath.Glob(filepath.Join(rt, "plugins", "*.tgz"))
	// Its plugins' UI goes to the windows attached to it.
	ui := app.NewUIRelay()
	cfg.SidecarUI = ui
	a, err := app.New(cfg)
	if err != nil {
		return fmt.Errorf("%w（--host 的密钥存在 <数据目录>/host/secrets；一个用过窗口版的数据目录请换一个 ALCOVE_DATA_DIR）", err)
	}
	ui.App = a
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.EnableHostHistory(cancel)
	// Terminal sessions live in the host (ADR 0017 决定 4).
	terms := app.NewHostTerminals(a)
	terms.Recover() // what ran before this start ended with it
	a.Terminals = terms
	// Keep the plugin channels live until Close has drained the terminals.
	if err := a.Start(context.WithoutCancel(ctx)); err != nil {
		a.Close()
		return fmt.Errorf("start: %w", err)
	}
	// The default folder's workspace, as the window's first start makes it.
	if _, err := a.EnsureWorkspace(ctx); err != nil {
		log.Printf("default workspace: %v", err)
	}
	log.Printf("alcove host ready; device %s (%s)", a.Identity.Device, a.Identity.ID)
	// This computer's windows connect here (ADR 0017 第 2 期).
	if err := a.ServeWindows(ctx); err != nil {
		if quiet {
			a.Close()
			return fmt.Errorf("无法启动宿主控制通道: %w", err)
		}
		log.Printf("window endpoint: %v", err)
	}
	// Pairing: a code at start, and a new one on each pairing signal
	// (SIGUSR1), to paste on the phone or desktop that will control it.
	pair := func() {
		if a.Mesh == nil {
			return
		}
		code, exp, err := a.Mesh.GeneratePairingCode(10 * time.Minute)
		if err != nil {
			log.Printf("pairing code: %v", err)
			return
		}
		fmt.Fprintf(os.Stderr, "配对码（%s 前有效，在手机或另一台电脑的「添加电脑」里粘贴）：\n%s\n", exp.Local().Format("15:04"), code)
	}
	var again <-chan os.Signal
	if !quiet {
		pair()
		again = pairSignal()
	}
	for {
		select {
		case <-ctx.Done():
			log.Printf("alcove host stopping")
			a.Close()
			return nil
		case <-again:
			pair()
		}
	}
}

// errHostRunning is lockHost's answer while another Alcove holds the data
// directory: a host without a window, or a window.
var errHostRunning = errors.New("另一个 Alcove（窗口或 --host）正在用这个数据目录")

// hostWanted reports whether Alcove was started as `alcove --host`.
func hostWanted(args []string) bool {
	for _, a := range args[1:] {
		if a == "--host" {
			return true
		}
	}
	return false
}

// hostEndpointExists reports whether a resident host published its window
// endpoint in data.
func hostEndpointExists(data string) (string, bool) {
	p := filepath.Join(data, "host", "endpoint.json")
	_, err := os.Stat(p)
	return p, err == nil
}
