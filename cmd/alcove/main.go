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
	"fmt"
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
	"github.com/yiyiSmallti/precinct-alcove/internal/cli"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/skillshare"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// Version is the version of a build without mygo.json's (go run).
var Version = "0.1.0-dev"

func main() {
	if runCodexAccount() || sshPrompt() {
		return
	}
	if handled, err := app.RunGitNativeCLI(); handled {
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	// Inside a Linux bot sandbox this binary is the sandbox's init process.
	if sandbox.IsInit(os.Args) {
		sandbox.InitMain(os.Args)
	}
	if cli.Wanted(os.Args) {
		os.Exit(runCLI(os.Args[1:]))
	}
	if queueWanted(os.Args) {
		if err := runQueue(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if terminalDaemonMain() {
		return
	}
	if runtime.GOOS == "darwin" {
		if err := agents.RestoreDesktopPATH(); err != nil {
			log.Printf("setting the login PATH: %v", err)
		}
	}
	if len(os.Args) >= 2 && os.Args[1] == app.MCPBridgeFlag {
		if len(os.Args) != 4 {
			os.Exit(2)
		}
		if err := app.RunMCPBridge(os.Args[2], os.Args[3]); err != nil {
			log.Fatal(err)
		}
		return
	}
	// Without a window (ADR 0017 第 2 期): no MyGo app at all.
	if hostWanted(os.Args) {
		attachConsole()
		if err := hostCommand(os.Args[1:]); err != nil {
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
	s.LoadLanguage(data)
	updater := &desktopUpdater{}
	s.Version, s.Updater = Version, updater
	cfg.Answerer, cfg.SidecarUI, cfg.Inbox, cfg.Browser, cfg.Pane = s, s, s.Inbox, s, s
	cfg.InboxSent = s.InboxSent
	cfg.ConfirmInstall, cfg.PluginsChanged = s.ConfirmInstall, s.PluginsChanged
	cfg.RuntimesChanged = s.RuntimesChanged
	cfg.TaskChanged = s.TaskChanged
	cfg.SoulChanged = s.SoulChanged
	connectNotices(&cfg, s)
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
	var quitAgreed, asking, updateAsking atomic.Bool
	var bg *background
	var editsAgreed atomic.Bool
	updater.request = func() {
		if !updateAsking.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer updateAsking.Store(false)
			approved := false
			defer func() {
				if !approved {
					editsAgreed.Store(false)
				}
			}()

			// Do the same save check as a normal quit, before the update
			// helper is started. A canceled confirmation must leave no helper
			// behind waiting for this process.
			if !editsAgreed.Load() && s.EditsUnsaved() {
				if n := s.SaveEdits(); n > 0 {
					where := "回到右栏的编辑器里可以保存它们。"
					if s.EditsAside() {
						where = "这些文件在这台电脑上：先从正在看的设备切回本机，再到右栏的编辑器里保存。"
					}
					if far := s.RemoteEdits(); far == n {
						where = "这些文件在另一台设备上：切到那台设备，在右栏打开它们再保存。"
					} else if far > 0 {
						where += fmt.Sprintf("其中 %d 个在另一台设备上，要切到那台设备保存。", far)
					}
					r, err := mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageWarning,
						Title: "更新 Alcove", Message: fmt.Sprintf("有 %d 个文件还没保存，更新会丢掉这些修改。", n),
						Detail: where, Buttons: []string{"不保存并更新", "取消更新"}, DefaultButton: 1, CancelButton: 1,
						DestructiveButtons: []int{0}})
					if err != nil || r.Button != 0 {
						return
					}
				}
				editsAgreed.Store(true)
			}

			local := s.WindowBoundTasks()
			running, _ := s.Activity()
			if hostData == "" {
				running += a.PendingBackgroundTasks()
			}
			if running > 0 {
				r, err := mygo.Dialog.Message(updateQuitOptions(running, local))
				if err != nil || r.Button != 0 {
					return
				}
				if err := endBeforeQuit(func() error {
					if err := s.StopTerminalDaemon(); err != nil {
						return err
					}
					if hostData == "" {
						if err := a.StopBackgroundTasks(context.Background()); err != nil {
							return err
						}
						return tasksOwner.Stop()
					}
					return nil
				}, s.HangUpTerminals); err != nil {
					mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageWarning, Title: "更新未完成", Message: "无法确认后台任务已结束，Alcove 保持打开。", Detail: err.Error()})
					return
				}
			}

			approved = true
			quitAgreed.Store(true)
			updater.relaunchNow()
		}()
	}
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		// Files being edited are saved, or asked about, first.
		if !editsAgreed.Load() && s.EditsUnsaved() {
			e.PreventDefault()
			go func() {
				if n := s.SaveEdits(); n > 0 {
					where := "回到右栏的编辑器里可以保存它们。"
					if s.EditsAside() {
						where = "这些文件在这台电脑上：先从正在看的设备切回本机，再到右栏的编辑器里保存。"
					}
					if far := s.RemoteEdits(); far == n {
						where = "这些文件在另一台设备上：切到那台设备，在右栏打开它们再保存。"
					} else if far > 0 {
						where += fmt.Sprintf("其中 %d 个在另一台设备上，要切到那台设备保存。", far)
					}
					r, err := mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageWarning,
						Title: "退出 Alcove", Message: fmt.Sprintf("有 %d 个文件还没保存，退出会丢掉这些修改。", n),
						Detail:  where,
						Buttons: []string{"不保存并退出", "取消"}, DefaultButton: 1, CancelButton: 1, DestructiveButtons: []int{0}})
					if err != nil || r.Button != 0 {
						updater.restarting.Store(false)
						return
					}
				}
				editsAgreed.Store(true)
				if updater.restarting.Load() {
					mygo.App.Relaunch()
				} else {
					mygo.App.Quit()
				}
			}()
			return
		}
		restarting := updater.restarting.Swap(false)
		local := s.WindowBoundTasks()
		running, _ := s.Activity()
		if hostData == "" {
			running += a.PendingBackgroundTasks()
		}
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
			defer func() {
				if !quitAgreed.Load() {
					editsAgreed.Store(false) // staying open: files may change again
				}
			}()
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
						if err := a.StopBackgroundTasks(context.Background()); err != nil {
							return err
						}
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
		s.StopRecovery()
		s.CloseEdits()
		cancelTasks()
		a.Runtimes.DetachTasks()
		s.ClosePreviewServer()
		s.CloseFiles()
		a.Close()
	})
	// alcove:// links: the one Alcove was started with, and those of later
	// starts. They go to the plugins once their sidecars are up.
	ready := make(chan struct{})
	mygo.App.OnOpenURL(func(u string) {
		// A skill share link is this window's: it shows what the link
		// holds, and nothing is installed before it is confirmed.
		if link, ok := skillshare.FromDeepLink(u); ok {
			go func() {
				<-ready
				s.OpenSkillLink(link, bg.show)
			}()
			return
		}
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
		material := mygo.VibrancyNone
		switch runtime.GOOS {
		case "darwin":
			opts.TitleBarStyle = mygo.TitleBarHidden
			// Centred in the pages' own title bar, on one line with its name
			// and the sidebar's buttons.
			opts.TrafficLightPosition = &mygo.Point{X: shell.TrafficLightX, Y: shell.TrafficLightY}
			material = mygo.VibrancySidebar
		case "windows":
			material = mygo.VibrancyMica
		}
		opts.Vibrancy = material
		win := mygo.NewWindow(opts)
		s.MainWindow = win
		s.Post = win.Update
		// A card's result files are listed again as the window gains focus:
		// they may have changed while another app was in front.
		win.OnFocus(s.WindowFocused)
		s.UseSystemKeyboard()
		s.SetWindowMaterial = func(on bool) {
			if on {
				win.SetVibrancy(material)
				return
			}
			win.SetVibrancy(mygo.VibrancyNone)
		}
		s.EnableBrowser(win)
		a.OnPanelTasks = func() { s.PanelTasksChanged(); win.Invalidate() }
		a.OnLayers = s.OnLayers
		// The browser's pages keep their sign-ins and site data apart from
		// the user's browsers and from Alcove's own.
		browsing := mygo.NewSession("browser")
		s.NewWebView = func() (*mygo.WebView, error) {
			return win.NewWebView(mygo.WebViewOptions{URL: "about:blank", BackgroundColor: "#ffffff",
				Page: mygo.PageOptions{Session: browsing, SwipeNavigation: true, PinchZoom: true}})
		}
		s.ClearWebCache = func() error { return browsing.ClearData(mygo.SiteDataCaches) }
		s.OpenPath = mygo.Shell.OpenPath
		s.Reveal = mygo.Shell.ShowItemInFolder
		s.CopyText = mygo.Clipboard.WriteText
		s.Trash = mygo.Shell.TrashItem
		a.TrashItem = mygo.Shell.TrashItem
		s.WatchDir = shell.WatchDir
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
		if st, err := a.Settings(); err == nil {
			bg.apply(st.Interface.Presence()) // before the icon shows
		}
		bg.start()
		s.ApplyPresence = bg.apply
		s.Raise = bg.show
		s.OnBackground = bg.set
		watchNetwork(s.WakeHostLinks)
		mygo.App.OnSecondInstance(func([]string, string) { bg.show() })
		// The Dock icon brings back a window closed into the menu bar.
		mygo.App.OnActivate(func(visible bool) {
			if !visible {
				bg.show()
			}
		})
		installNotifications(s, win, bg)
		s.SaveFile = func(name string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: "导出 ZIP 文件", DefaultPath: name,
				Filters: []mygo.FileFilter{{Name: "Zip", Extensions: []string{"zip"}}}})
		}
		s.SaveImage = func(name string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: "保存截图", DefaultPath: name,
				Filters: []mygo.FileFilter{{Name: "PNG 图片", Extensions: []string{"png"}}}})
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
		s.PickThemeFile = func() (string, error) {
			files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "导入主题",
				Filters: []mygo.FileFilter{{Name: "主题文件", Extensions: []string{"json", "jsonc", "yaml", "yml"}}}})
			if err != nil || len(files) == 0 {
				return "", err
			}
			return files[0], nil
		}
		s.PickCookies = func() (string, error) {
			files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "导入登录",
				Filters: []mygo.FileFilter{{Name: "Cookie 文件", Extensions: []string{"json", "txt"}}}})
			if err != nil || len(files) == 0 {
				return "", err
			}
			return files[0], nil
		}
		s.SaveThemeFile = func(name string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: "导出主题", DefaultPath: name,
				Filters: []mygo.FileFilter{{Name: "Alcove 主题", Extensions: []string{"json"}}}})
		}
		s.PickImages = func() ([]string, error) {
			return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "选择图片", Multiple: true,
				Filters: []mygo.FileFilter{{Name: "图片", Extensions: []string{"png", "jpg", "jpeg", "gif", "webp"}}}})
		}
		s.SetTerminalStore(hostData, func() ([]string, error) {
			return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "导入终端配置或主题", Multiple: true})
		})
		s.PickFiles = func() ([]string, error) {
			return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "添加附件", Multiple: true})
		}
		go func() {
			if err := a.Start(context.Background()); err != nil {
				log.Printf("start: %v", err)
				s.StartFailed(err)
			}
			s.Load()
			s.CheckStartupFlows()
			if hostData == "" {
				s.StartRecovery()
				go a.RestoreBackgroundTasks(taskCtx)
			}
			if hostData != "" {
				// The tasks run in the resident host: show it, and come
				// back to it after it restarts.
				if err := s.UseHost(func(ctx context.Context) (string, error) { return a.AttachHost(ctx, hostData) }); err != nil {
					log.Printf("attach to the resident host: %v", err)
				}
			}
			s.RestoreHostLinks()
			close(ready)
			s.StartPorts(context.Background())
			s.StartHibernation()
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
