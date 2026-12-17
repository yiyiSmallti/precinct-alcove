// Command alcove is the desktop app: it loads Alcove's state, starts the
// bridge and the plugins' sidecars, and opens the window.
//
// The bundled runtime is runtime/ in the app's resources (next to the
// executable on Windows, Contents/Resources in the macOS .app), staged by
// installer/stage-runtime.sh. For development these variables point at a
// runtime elsewhere:
//
//	ALCOVE_NODE        node executable
//	ALCOVE_INDEX       Index runtime entry script (index/bin.js)
//	ALCOVE_RUNTIME_MODULES  Alcove node_modules containing pi-ai
//	ALCOVE_DATA_DIR    data directory (default: the platform's)
//
// Development builds (version ending in -dev) also read
// ALCOVE_DEV_TRUSTED_KEYS and ALCOVE_DEV_ALLOW_UNSIGNED (trust.go).
package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// Version is the version of a build without mygo.json's (go run).
var Version = "0.1.0-dev"

func main() {
	// Inside a Linux bot sandbox this binary is the sandbox's init process.
	if sandbox.IsInit(os.Args) {
		sandbox.InitMain(os.Args)
	}
	if terminalDaemonMain() {
		return
	}
	if runtime.GOOS == "darwin" {
		if err := agents.RestoreDesktopPATH(); err != nil {
			log.Printf("setting the login PATH: %v", err)
		}
	}
	// Without a window (ADR 0017 第 2 期): no MyGo app at all.
	if hostWanted(os.Args) {
		if err := runHost(); err != nil {
			log.Fatal(err)
		}
		return
	}
	data, err := paths.DataDir()
	if err != nil {
		log.Fatal(err)
	}
	mygo.App.SetName("Alcove")
	if v := mygo.App.Version(); v != "" {
		Version = v
	}
	// A second start hands its arguments (e.g. an alcove:// link) to the
	// running one, whose OnOpenURL gets it, and exits.
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	setupLogs(paths.Layout{Root: data}.Logs())
	// A host without a window may hold the data directory: one Alcove at a time.
	// A resident host (alcove --host) may hold the data directory: then this
	// window is its client (ADR 0017 第 2 期), with an Alcove of its own in
	// <data>/host/window only to drive the window, switched to the host.
	hostData := ""
	unlockHost, err := lockHost(data)
	if err != nil {
		if _, ok := hostEndpointExists(data); !ok {
			mygo.App.WhenReady(func() {
				mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageWarning, Title: "Alcove 已在运行",
					Message: err.Error(), Detail: "先停掉另一个 Alcove，再打开窗口。"})
				mygo.App.Quit()
			})
			mygo.App.Run()
			return
		}
		hostData, data = data, filepath.Join(data, "host", "window")
		if unlockHost, err = lockHost(data); err != nil {
			log.Fatal(err)
		}
	}
	defer unlockHost()
	log.Printf("alcove %s starting", Version)
	nodeDir, rt := bundledRuntime()
	node := "node"
	if runtime.GOOS == "windows" {
		node = "node.exe"
	}
	indexBin := env("ALCOVE_INDEX", filepath.Join(rt, "index", "bin.js"))
	if !exists(indexBin) && exists(filepath.Join("..", "precinct-index", "bin.js")) {
		if abs, err := filepath.Abs(filepath.Join("..", "precinct-index", "bin.js")); err == nil {
			indexBin = abs
		}
	}
	modules := env("ALCOVE_RUNTIME_MODULES", filepath.Join(rt, "node_modules"))
	if os.Getenv("ALCOVE_RUNTIME_MODULES") == "" && !exists(modules) {
		if dev := filepath.Join(filepath.Dir(indexBin), "node_modules"); exists(dev) {
			modules, _ = filepath.Abs(dev)
		}
	}
	// A -dev build keeps the plugin contract of its base version (a
	// plugin's alcove.host range would treat 0.1.8-dev as before 0.1.8);
	// the full version stays for display and development trust.
	cfg := app.Config{
		DataDir:        data,
		AlcoveVersion:  strings.TrimSuffix(Version, "-dev"),
		Node:           env("ALCOVE_NODE", filepath.Join(nodeDir, node)),
		IndexBin:       indexBin,
		RuntimeModules: modules,
		// Session layers (ADR 0015): the layerfs command shipped beside the
		// runtime, or one named by ALCOVE_LAYERFS until the bundle carries
		// it; without one, folders that are not git repositories run as
		// before.
		LayerFS: env("ALCOVE_LAYERFS", filepath.Join(rt, "layerfs", "layerfs")),
	}
	// Tasks outside a project (最近会话) live in ~/Alcove, where Finder shows what its tasks made;
	// workspaces may not be inside the data directory.
	if home, err := os.UserHomeDir(); err == nil {
		cfg.ScratchDir = filepath.Join(home, "Alcove")
	}
	if cfg.TrustedKeys, cfg.AllowUnsigned, err = trust(Version, os.Getenv); err != nil {
		log.Fatal(err)
	}
	s := shell.New(nil)
	updater := &desktopUpdater{}
	s.Version, s.Updater = Version, updater
	cfg.Answerer, cfg.SidecarUI, cfg.Inbox, cfg.Browser, cfg.Pane = s, s, s.Inbox, s, s
	cfg.ConfirmInstall, cfg.PluginsChanged = s.ConfirmInstall, s.PluginsChanged
	cfg.RuntimesChanged = s.RuntimesChanged
	cfg.TaskChanged = s.TaskChanged
	cfg.SoulChanged = s.SoulChanged
	cfg.ConfirmTask = s.ConfirmTask
	cfg.ConfirmVault = s.ConfirmVault
	// The plugin market ships with Alcove (installer/stage-market.sh).
	// A window of a resident host runs no plugins of its own: the host's show.
	if hostData == "" {
		cfg.Preinstall, _ = filepath.Glob(filepath.Join(rt, "plugins", "*.tgz"))
		cfg.DetectLocalAgents = true
	}
	a, err := app.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	s.App = a
	tasksOwner := taskDaemon(data)
	taskCtx, cancelTasks := context.WithCancel(context.Background())
	defer cancelTasks()
	if hostData == "" {
		a.Runtimes.Background = tasksOwner.TaskConnection
		s.EnableTerminalDaemon(data)
	}
	a.Terminals = s
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	a.OnBackgroundNote = s.BackgroundNote
	a.OnSessionNotice = func(string) {
		if p := s.Post; p != nil {
			p(func() {})
		}
	}
	a.OnSidecarState = s.OnSidecarState

	// Ask before interrupting work. Closing the window does neither,
	// Alcove stays in the menu bar (ADR 0017). Dialog.Message waits for the
	// main thread, so it runs aside and quits again once the user agrees.
	var quitAgreed, asking atomic.Bool
	var bg *background
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		restarting := updater.restarting.Swap(false)
		local := s.WindowBoundTasks()
		running, _ := s.Activity()
		if quitAgreed.Load() || !asking.Load() && (running == 0 || restarting && local == 0) {
			if bg != nil {
				bg.quitting.Store(true)
			}
			return
		}
		e.PreventDefault()
		if !asking.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer asking.Store(false)
			r, err := mygo.Dialog.Message(quitOptions(running, local))
			if err != nil || r.Button < 0 || r.Button > 1 {
				return
			}
			if r.Button == 0 {
				if s.WindowBoundTasks() > 0 {
					if bg != nil {
						mygo.RunOnMain(bg.win.Hide)
					}
					return
				}
				s.DetachTerminals()
			} else {
				if err := endBeforeQuit(func() error {
					if err := s.StopTerminalDaemon(); err != nil {
						return err
					}
					if hostData == "" {
						return tasksOwner.Stop()
					}
					return nil
				}, s.HangUpTerminals); err != nil {
					mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageWarning, Title: "未能全部结束", Message: "无法确认后台任务已结束，Alcove 将保持打开。", Detail: err.Error() + "。请检查守护进程状态后重试。"})
					return
				}
			}
			quitAgreed.Store(true)
			if restarting {
				mygo.App.Relaunch()
			} else {
				mygo.App.Quit()
			}
		}()
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if !quitAgreed.Load() {
			s.DetachTerminals()
		}
		cancelTasks()
		a.Runtimes.DetachTasks()
		s.ClosePreviewServer()
		a.Close()
	})
	// alcove:// links: the one Alcove was started with, and those of later
	// starts. They go to the plugins once their sidecars are up.
	ready := make(chan struct{})
	mygo.App.OnOpenURL(func(u string) {
		go func() {
			<-ready
			// Attached to a resident host: its plugins take the link.
			if id := s.HostID(); id != "" {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				rc, err := a.Mesh.Connect(ctx, id)
				if err == nil {
					err = rc.Call(ctx, mesh.MethodDeepLink, map[string]string{"url": u}, nil)
				}
				if err != nil {
					log.Printf("deep link %s to the resident host: %v", u, err)
				}
			} else if err := a.Sidecars.DeepLink(context.Background(), u); err != nil {
				log.Printf("deep link %s: %v", u, err)
			}
			// The link is for a plugin: show its page, where what the link
			// asks for (an org join to confirm, a sign-in in progress) is.
			if name := sidecar.LinkPlugin(u); name != "" {
				s.OpenPlugin(name, bg.show)
			}
		}()
	})
	mygo.App.WhenReady(func() {
		opts := mygo.WindowOptions{Title: "Alcove", Width: 1280, Height: 800, MinWidth: 960, MinHeight: 600, Content: ui.View(s.View)}
		// The window's ground is the system's material, as the Precinct
		// design system has it: Liquid Glass on the Mac, with the sidebar
		// on it and the traffic lights over it; Mica on Windows 11.
		switch runtime.GOOS {
		case "darwin":
			opts.TitleBarStyle = mygo.TitleBarHidden
			opts.Vibrancy = mygo.VibrancySidebar
		case "windows":
			opts.Vibrancy = mygo.VibrancyMica
		}
		win := mygo.NewWindow(opts)
		s.Post = win.Update
		s.EnableOpenUI(win)
		a.OnPanelTasks = func() { s.PanelTasksChanged(); win.Invalidate() }
		a.OnLayers = s.OnLayers
		// The browser's pages keep their sign-ins and site data apart from
		// the user's browsers and from Alcove's own.
		browsing := mygo.NewSession("browser")
		s.NewWebView = func() (*mygo.WebView, error) {
			return win.NewWebView(mygo.WebViewOptions{URL: "about:blank", BackgroundColor: "#ffffff",
				Page: mygo.PageOptions{Session: browsing, SwipeNavigation: true, PinchZoom: true}})
		}
		s.OpenPath = mygo.Shell.OpenPath
		s.Reveal = mygo.Shell.ShowItemInFolder
		s.CopyText = mygo.Clipboard.WriteText
		s.PickFolder = func() (string, error) {
			dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "选择工作区文件夹", Directory: true, CreateDirectories: true})
			if err != nil || len(dirs) == 0 {
				return "", err
			}
			return dirs[0], nil
		}
		bg = newBackground(win, s.Activity, s.UpdateReady, func() {
			if s.Updater != nil {
				s.Updater.Relaunch()
			}
		}, s.KeepAwake)
		bg.start()
		s.OnBackground = bg.set
		mygo.App.OnSecondInstance(func([]string, string) { bg.show() })
		// The Dock icon brings back a window closed into the menu bar.
		mygo.App.OnActivate(func(visible bool) {
			if !visible {
				bg.show()
			}
		})
		// New conversation items: a notification (needs a built app) and
		// the unread total on the Dock icon. A click opens the conversation.
		if mygo.NotificationsSupported() {
			s.Notify = func(plugin, title, subtitle, body string) {
				n := mygo.NewNotification(mygo.NotificationOptions{Title: title, Subtitle: subtitle, Body: body, Group: plugin})
				n.OnClick(func() {
					bg.show()
					s.OpenInbox(plugin)
				})
				if err := n.Show(); err != nil && err != mygo.ErrNotificationsDenied {
					log.Printf("notification: %v", err)
				}
			}
		}
		s.SetBadge = mygo.App.Dock.SetBadge
		s.Active = mygo.App.IsActive
		s.SaveFile = func(name string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: "导出诊断包", DefaultPath: name,
				Filters: []mygo.FileFilter{{Name: "Zip", Extensions: []string{"zip"}}}})
		}
		s.SaveBotFile = func(name string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: "导出 Bot", DefaultPath: name,
				Filters: []mygo.FileFilter{{Name: "Alcove Bot", Extensions: []string{"alcovebot"}}}})
		}
		s.PickBotFile = func() (string, error) {
			files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "导入 Bot",
				Filters: []mygo.FileFilter{{Name: "Alcove Bot", Extensions: []string{"alcovebot"}}}})
			if err != nil || len(files) == 0 {
				return "", err
			}
			return files[0], nil
		}
		s.PickFile = func() (string, error) {
			files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "选择插件包",
				Filters: []mygo.FileFilter{{Name: "Alcove 插件包", Extensions: []string{"tgz"}}}})
			if err != nil || len(files) == 0 {
				return "", err
			}
			return files[0], nil
		}
		s.PickImages = func() ([]string, error) {
			return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "选择图片", Multiple: true,
				Filters: []mygo.FileFilter{{Name: "图片", Extensions: []string{"png", "jpg", "jpeg", "gif", "webp"}}}})
		}
		s.PickFiles = func() ([]string, error) {
			return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "添加附件", Multiple: true})
		}
		go func() {
			if err := a.Start(context.Background()); err != nil {
				log.Printf("start: %v", err)
				s.StartFailed(err)
			}
			s.Load()
			if hostData == "" {
				go a.RestoreBackgroundTasks(taskCtx)
			}
			if hostData != "" {
				// The tasks run in the resident host: show it, and come
				// back to it after it restarts.
				if err := s.UseHost(func(ctx context.Context) (string, error) { return a.AttachHost(ctx, hostData) }); err != nil {
					log.Printf("attach to the resident host: %v", err)
				}
			}
			close(ready)
			s.StartUpdates(context.Background())
		}()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// bundledRuntime returns where the shipped node is and the runtime
// directory (Index and shared modules); in a built app both are runtime/ in
// its resources.
func bundledRuntime() (nodeDir, rt string) {
	res, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return "runtime", "runtime"
	}
	if rt := filepath.Join(res, "runtime"); exists(rt) {
		return rt, rt
	}
	// go run: resources/ as stage-runtime.sh left it, one directory per
	// platform.
	plat := filepath.Join(res, runtime.GOOS+"-"+runtime.GOARCH, "runtime")
	return plat, plat
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
