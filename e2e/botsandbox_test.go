//go:build e2e

// Bot sandbox (ADR 0012 B3) failure modes, written before the e2e:
//   - a script writes or lists the owner's ~/.ssh, or reads the Alcove data
//     directory outside its bot home, or writes the main checkout instead
//     of the card's worktree;
//   - the worktree is writable but a commit fails because the git common
//     dir parts are not;
//   - the process bypasses the proxy (no proxy variables, or straight to an
//     IP) and reaches the network;
//   - the proxy admits a host outside permissions.network (IP literal of an
//     allowed host, a look-alike suffix), or refuses an allowed one;
//   - with the user's upstream proxy set and no NO_PROXY bypass, "*" reaches
//     this device through it (HTTP or CONNECT), or a host listed by name no
//     longer goes through it;
//   - the secret is missing from the environment, or its value reaches the
//     exec result, the streamed output (split across writes) or the run
//     record instead of «secret:name»;
//   - the wall-clock limit does not kill a running command, the sandbox
//     stays usable afterwards, or the failure carries no reason.
//
// Writes e2e/report/bot-sandbox-<os>.md. Only loopback servers; the probe
// file a broken sandbox would leave in ~/.ssh is removed.
package e2e

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
)

func TestBotSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("bot sandbox: macOS and Linux only in phase B3")
	}
	work := shortTemp(t)
	// Linux: the stand-alone init binary that ships next to Alcove.
	initExe := ""
	if runtime.GOOS == "linux" {
		initExe = filepath.Join(work, sandbox.InitBinary)
		build := exec.Command("go", "build", "-o", initExe, "../cmd/alcove-sandbox-init")
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", sandbox.InitBinary, err, out)
		}
	}
	a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), AlcoveVersion: alcoveVersion,
		Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-", SandboxInit: initExe})
	if err != nil {
		t.Fatal(err)
	}
	kind := a.Sandboxes.Kind()
	r := &report{t: t, title: "Bot 沙盒（ADR 0012 B3）：文件、网络白名单、密钥、墙钟上限", file: "bot-sandbox-" + runtime.GOOS + ".md"}
	defer r.write(fmt.Sprintf("%s/%s · 沙盒 %s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotSandbox$' -count=1 -v`（Linux 需要 bubblewrap 和允许非特权用户命名空间）。经 `app.New` 起的宿主调用 `App.SetBotSecret` 与 `App.Sandboxes.Open/Exec`；网络只用本机回环上的 HTTP/HTTPS 服务，白名单用主机名区分。",
		runtime.GOOS, runtime.GOARCH, kind, time.Now().UTC().Format(time.RFC3339)))
	check := func(name string, ok bool, detail string) {
		t.Helper()
		var err error
		if !ok {
			err = fmt.Errorf("assertion failed")
		}
		r.step(name, err, detail)
	}
	if kind == "none" {
		check("这台设备支持沙盒", false, "Kind() = none")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// A repository with a card worktree on alcove/card-1.
	repo := filepath.Join(work, "repo")
	wt := filepath.Join(work, "wt")
	gitRun(t, "", "init", "-q", "-b", "main", repo)
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644)
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "init")
	gitRun(t, repo, "worktree", "add", "-q", "-b", "alcove/card-1", wt)

	secret := "ghp_" + randHex(18)
	if err := a.SetBotSecret("github-token", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	names, _ := a.BotSecrets()
	check("密钥只登记名字", len(names) == 1 && names[0] == "github-token", fmt.Sprint(names))

	// Loopback servers; "localhost" is allowed, its IP literal is not.
	var hits sync.Map
	h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Store(req.Host, true)
		io.WriteString(w, "hello from "+req.Host)
	})
	plain := httptest.NewServer(h)
	defer plain.Close()
	tlsSrv := httptest.NewTLSServer(h)
	defer tlsSrv.Close()
	plainPort := mustPort(t, plain.URL)
	tlsPort := mustPort(t, tlsSrv.URL)

	var ended sandbox.Status
	var endedOnce sync.WaitGroup
	endedOnce.Add(1)
	sb, err := a.Sandboxes.Open(ctx, sandbox.Policy{
		BotID: "weekly-report", CardID: "card-1", Worktree: wt, Repo: repo,
		Network: []string{"localhost", "*.example.com"}, Secrets: []string{"github-token"},
	}, func(st sandbox.Status) { ended = st; endedOnce.Done() })
	if err != nil {
		check("打开沙盒", false, err.Error())
		return
	}
	check("打开沙盒", true, fmt.Sprintf("%s，home=%s", sb.ID(), sb.Home()))
	run := func(script string, env map[string]string) sandbox.Result {
		t.Helper()
		res, err := sb.Exec(ctx, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", script}, Env: env})
		if err != nil {
			t.Fatalf("exec %q: %v", script, err)
		}
		return res
	}
	short := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) > 160 {
			s = s[:160] + "…"
		}
		return s
	}

	// A denial only counts when the sandbox ran the command and the system
	// refused the operation, not when the command never started.
	res := run(`echo sandbox-ok`, nil)
	if !check2(r, "沙盒里的命令能跑", res.ExitCode == 0 && strings.TrimSpace(res.Stdout) == "sandbox-ok", short(res.Stdout+res.Stderr)) {
		t.FailNow()
	}
	refused := func(res sandbox.Result) bool {
		e := strings.ToLower(res.Stderr + res.Stdout)
		return res.ExitCode != 0 && (strings.Contains(e, "operation not permitted") || strings.Contains(e, "permission denied") ||
			strings.Contains(e, "read-only file system") || strings.Contains(e, "no such file or directory"))
	}

	// --- files ---
	home, _ := os.UserHomeDir()
	ssh := filepath.Join(home, ".ssh")
	probe := filepath.Join(ssh, "alcove-sandbox-probe-"+randHex(6))
	_, statErr := os.Stat(ssh)
	res = run(fmt.Sprintf(`mkdir -p %q; echo probe > %q`, ssh, probe), nil)
	_, leaked := os.Stat(probe)
	if leaked == nil {
		os.Remove(probe)
	}
	check("写 ~/.ssh 被拒", refused(res) && leaked != nil, fmt.Sprintf("exit=%d，宿主上探针文件不存在=%v，stderr=%s", res.ExitCode, leaked != nil, short(res.Stderr)))
	if statErr == nil {
		res = run(fmt.Sprintf(`ls %q`, ssh), nil)
		check("列 ~/.ssh 被拒", refused(res) && !strings.Contains(res.Stdout, "id_"), fmt.Sprintf("exit=%d，stderr=%s", res.ExitCode, short(res.Stderr)))
	} else {
		r.skip("列 ~/.ssh 被拒", "这台机器没有 ~/.ssh")
	}
	settings := filepath.Join(work, "data", "identity.json")
	res = run(fmt.Sprintf(`cat %q`, settings), nil)
	check("读 Alcove 数据目录里别的东西被拒", refused(res) && res.Stdout == "", fmt.Sprintf("identity.json：exit=%d，stderr=%s", res.ExitCode, short(res.Stderr)))
	res = run(`echo note > "$HOME/note.txt" && cat "$HOME/note.txt"`, nil)
	check("写 bot 自己的 home", res.ExitCode == 0 && strings.TrimSpace(res.Stdout) == "note", short(res.Stdout+res.Stderr))
	res = run(fmt.Sprintf(`echo x >> %q`, filepath.Join(repo, "README.md")), nil)
	// Linux mounts a private tmpfs on /tmp, where the write may land on a
	// throwaway copy; what counts is that the owner's file is unchanged.
	readme, _ := os.ReadFile(filepath.Join(repo, "README.md"))
	check("写主检出（worktree 之外）被拒", string(readme) == "hi\n" && (refused(res) || runtime.GOOS == "linux"), fmt.Sprintf("宿主上 README.md 未变=%v，exit=%d，stderr=%s", string(readme) == "hi\n", res.ExitCode, short(res.Stderr)))
	gitEnv := map[string]string{"GIT_AUTHOR_NAME": "bot", "GIT_AUTHOR_EMAIL": "bot@example.invalid", "GIT_COMMITTER_NAME": "bot", "GIT_COMMITTER_EMAIL": "bot@example.invalid", "GIT_CONFIG_NOSYSTEM": "1"}
	res = run(fmt.Sprintf(`cd %q && echo change > card.txt && git add card.txt && git commit -qm "card work" && git log --oneline -1`, wt), gitEnv)
	out, _ := exec.Command("git", "-C", repo, "log", "--oneline", "-1", "alcove/card-1").Output()
	check("在卡片 worktree 里写文件并提交", res.ExitCode == 0 && strings.Contains(string(out), "card work"), fmt.Sprintf("exit=%d，宿主上 alcove/card-1：%s；stderr=%s", res.ExitCode, strings.TrimSpace(string(out)), short(res.Stderr)))

	// --- network ---
	res = run(fmt.Sprintf(`curl -sS -m 10 http://localhost:%s/ok`, plainPort), nil)
	check("白名单内（HTTP，localhost）通过", res.ExitCode == 0 && strings.Contains(res.Stdout, "hello from localhost"), short(res.Stdout+res.Stderr))
	res = run(fmt.Sprintf(`curl -sS -k -m 10 https://localhost:%s/ok`, tlsPort), nil)
	check("白名单内（HTTPS CONNECT，localhost）通过", res.ExitCode == 0 && strings.Contains(res.Stdout, "hello from localhost"), short(res.Stdout+res.Stderr))
	res = run(fmt.Sprintf(`curl -sS -m 10 -o /dev/null -w '%%{http_code}' http://127.0.0.1:%s/ok`, plainPort), nil)
	check("白名单外（同一服务的 IP 127.0.0.1）被拒", strings.TrimSpace(res.Stdout) == "403", "HTTP "+short(res.Stdout)+" "+short(res.Stderr))
	res = run(`curl -sS -k -m 10 https://evil-example.com/ 2>&1; echo; curl -sS -m 10 -o /dev/null -w '%{http_code}' http://notexample.com/`, nil)
	check("白名单外域名（HTTPS 与 HTTP，相似后缀）被拒", strings.Contains(res.Stdout, "403") && strings.HasSuffix(strings.TrimSpace(res.Stdout), "403"), short(res.Stdout))
	res = run(fmt.Sprintf(`curl -sS -m 5 --noproxy '*' http://127.0.0.1:%s/direct`, plainPort), nil)
	_, directHit := hits.Load("127.0.0.1:" + plainPort)
	check("绕过代理直连被拒", res.ExitCode != 0 && strings.Contains(res.Stderr, "curl:") && !directHit, fmt.Sprintf("exit=%d，服务端收到直连=%v，stderr=%s", res.ExitCode, directHit, short(res.Stderr)))

	// --- secrets ---
	var streamed strings.Builder
	var smu sync.Mutex
	res2, err := sb.Exec(ctx, sandbox.ExecRequest{
		Argv:     []string{"/bin/sh", "-c", `test -n "$GITHUB_TOKEN" && echo "len=${#GITHUB_TOKEN}"; half=$(printf %s "$GITHUB_TOKEN" | cut -c1-10); rest=$(printf %s "$GITHUB_TOKEN" | cut -c11-); printf 'token=%s' "$half"; sleep 0.3; printf '%s\n' "$rest"; echo "err=$GITHUB_TOKEN" >&2`},
		OnOutput: func(stream string, b []byte) { smu.Lock(); streamed.Write(b); smu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	// Secrets reach the sandbox outside any process's argv on the host.
	slow := make(chan struct{})
	go func() {
		sb.Exec(ctx, sandbox.ExecRequest{Argv: []string{"/bin/sleep", "2"}})
		close(slow)
	}()
	time.Sleep(700 * time.Millisecond)
	psArgs, _ := exec.Command("ps", "-axwwo", "args").Output()
	<-slow
	check("宿主进程的命令行里没有密钥原文", len(psArgs) > 0 && !strings.Contains(string(psArgs), secret), "ps -axwwo args")
	check("密钥在环境变量里", strings.Contains(res2.Stdout, fmt.Sprintf("len=%d", len(secret))), short(res2.Stdout))
	marker := "«secret:github-token»"
	check("结果里只有记号（跨两次写入的值也替换）", strings.Contains(res2.Stdout, "token="+marker) && strings.Contains(res2.Stderr, "err="+marker) && !strings.Contains(res2.Stdout+res2.Stderr, secret), short(res2.Stdout)+" / "+short(res2.Stderr))
	check("流式输出里只有记号", strings.Contains(streamed.String(), marker) && !strings.Contains(streamed.String(), secret), short(streamed.String()))
	content, err := sb.ReadFile(ctx, filepath.Join(sb.Home(), "note.txt"))
	_ = run(`printf '%s' "$GITHUB_TOKEN" > "$HOME/leak.txt"`, nil)
	leak, _ := sb.ReadFile(ctx, filepath.Join(sb.Home(), "leak.txt"))
	check("经沙盒读文件也替换密钥", err == nil && strings.TrimSpace(content) == "note" && leak == marker, short(leak))
	_, err = sb.Exec(ctx, sandbox.ExecRequest{Argv: []string{"true"}, Env: map[string]string{"GITHUB_TOKEN": "x"}})
	check("请求不能改写密钥或代理变量", err != nil, fmt.Sprint(err))
	_, err = sb.Exec(ctx, sandbox.ExecRequest{Argv: []string{"true"}, Env: map[string]string{"LD_PRELOAD": filepath.Join(sb.Home(), "x.so")}})
	_, err2 := sb.Exec(ctx, sandbox.ExecRequest{Argv: []string{"true"}, Env: map[string]string{"DYLD_INSERT_LIBRARIES": filepath.Join(sb.Home(), "x.dylib")}})
	check("请求不能设置加载器变量（LD_*、DYLD_*）", err != nil && err2 != nil, fmt.Sprint(err))

	// --- the file API ---
	os.MkdirAll(filepath.Join(sb.Home(), "notes dir"), 0o700)
	os.WriteFile(filepath.Join(sb.Home(), "meeting notes.md"), []byte("x"), 0o600)
	entries, err := sb.List(ctx, sb.Home())
	check("列目录保留名字里的空格", err == nil && slices.Contains(entries, "meeting notes.md") && slices.Contains(entries, "notes dir/") && !slices.Contains(entries, "notes.md"), fmt.Sprint(entries, err))
	big := strings.Repeat("0123456789abcdef", (sandbox.MaxOutput/16)+1)
	os.WriteFile(filepath.Join(sb.Home(), "big.txt"), []byte(big), 0o600)
	_, err = sb.ReadFile(ctx, filepath.Join(sb.Home(), "big.txt"))
	check("超过上限的文件读取报错而不是只给尾部", err != nil && strings.Contains(err.Error(), "MiB"), fmt.Sprint(err))

	// --- a command's background processes end with it ---
	res = run(`/bin/sleep 62 </dev/null >/dev/null 2>&1 & echo started`, nil)
	time.Sleep(300 * time.Millisecond)
	ps, _ := exec.Command("ps", "-axo", "command").Output()
	check("命令结束时它留在后台的进程一起结束", strings.Contains(res.Stdout, "started") && !strings.Contains(string(ps), "sleep 62"), "ps 里没有 sleep 62")

	// --- per-command timeout leaves the sandbox open ---
	res, err = sb.Exec(ctx, sandbox.ExecRequest{Argv: []string{"/bin/sleep", "20"}, Timeout: 500 * time.Millisecond})
	check("单条命令超时被杀、沙盒仍可用", err == nil && res.Killed && strings.Contains(res.Reason, "命令超过时限") && sb.Status().State == "open", fmt.Sprintf("%+v", res.Reason))
	sb.Close()
	endedOnce.Wait()
	check("关闭沙盒", ended.State == "closed", ended.State)

	// --- git paths come from the host's repository, not the worktree's .git ---
	// A bot that rewrote its worktree's .git to point at a repository of its
	// own, whose objects link to a private directory, gains nothing on reopen.
	private := filepath.Join(work, "private")
	os.MkdirAll(private, 0o700)
	fake := filepath.Join(sb.Home(), "fake.git")
	gitRun(t, "", "init", "-q", "--bare", fake)
	os.RemoveAll(filepath.Join(fake, "objects"))
	os.Symlink(private, filepath.Join(fake, "objects"))
	os.MkdirAll(filepath.Join(fake, "worktrees", "wt"), 0o755)
	os.WriteFile(filepath.Join(fake, "worktrees", "wt", "gitdir"), []byte(filepath.Join(wt, ".git")+"\n"), 0o644)
	dotgit, _ := os.ReadFile(filepath.Join(wt, ".git"))
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(fake, "worktrees", "wt")+"\n"), 0o644)
	// Its config would run a command in any host git that followed it.
	hostMarker := filepath.Join(work, "fsmonitor-ran")
	hook := filepath.Join(sb.Home(), "fsmonitor.sh")
	os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+hostMarker+"\n"), 0o755)
	gitRun(t, "", "--git-dir", fake, "config", "core.fsmonitor", hook)
	_, err = a.Sandboxes.Open(ctx, sandbox.Policy{BotID: "weekly-report", CardID: "card-1", Worktree: wt, Repo: repo}, nil)
	check("worktree 的 .git 被改指别的仓库时拒绝打开", err != nil && strings.Contains(err.Error(), "不指向这个仓库"), fmt.Sprint(err))
	wtInfo := &worktree.Info{Name: "wt", Path: wt, Branch: "alcove/card-1"}
	_, _, statusErr := worktree.Status(wtInfo, repo)
	mergeErr := worktree.Merge(wtInfo, repo, "probe")
	_, ranErr := os.Stat(hostMarker)
	check("宿主的 git 操作不跟随被改的 .git（不执行其配置里的命令）", statusErr != nil && mergeErr != nil && ranErr != nil, fmt.Sprintf("status：%v；merge：%v；宿主上标记文件不存在=%v", statusErr, mergeErr, ranErr != nil))
	os.WriteFile(filepath.Join(wt, ".git"), dotgit, 0o644)
	// The same through the admin directory's commondir, which the sandbox can write.
	commondir := filepath.Join(repo, ".git", "worktrees", "wt", "commondir")
	cdOrig, _ := os.ReadFile(commondir)
	os.WriteFile(commondir, []byte(fake+"\n"), 0o644)
	_, err = a.Sandboxes.Open(ctx, sandbox.Policy{BotID: "weekly-report", CardID: "card-1", Worktree: wt, Repo: repo}, nil)
	_, _, statusErr = worktree.Status(wtInfo, repo)
	_, ranErr = os.Stat(hostMarker)
	check("commondir 被改指别的仓库时拒绝打开、宿主 git 也不跟随", err != nil && statusErr != nil && ranErr != nil, fmt.Sprintf("open：%v；status：%v", err, statusErr))
	os.WriteFile(commondir, cdOrig, 0o644)
	if _, _, err := worktree.Status(wtInfo, repo); err != nil {
		check("改回后宿主 git 正常", false, err.Error())
	}
	// A per-worktree config (read with extensions.worktreeConfig) is not followed either.
	gitRun(t, repo, "config", "extensions.worktreeConfig", "true")
	cfgWt := filepath.Join(repo, ".git", "worktrees", "wt", "config.worktree")
	os.WriteFile(cfgWt, []byte("[core]\n\tfsmonitor = "+hook+"\n"), 0o644)
	_, err = a.Sandboxes.Open(ctx, sandbox.Policy{BotID: "weekly-report", CardID: "card-1", Worktree: wt, Repo: repo}, nil)
	_, _, statusErr = worktree.Status(wtInfo, repo)
	_, ranErr = os.Stat(hostMarker)
	check("worktree 自带 config.worktree 时拒绝打开、宿主 git 也不读它", err != nil && statusErr != nil && ranErr != nil, fmt.Sprintf("open：%v；status：%v", err, statusErr))
	os.Remove(cfgWt)
	gitRun(t, repo, "config", "--unset", "extensions.worktreeConfig")
	// HEAD sits in the admin directory too: the host must not commit a
	// card's changes onto another branch the sandbox turned it to.
	gitRun(t, repo, "branch", "victim", "main")
	victimBefore, _ := exec.Command("git", "-C", repo, "rev-parse", "victim").Output()
	headFile := filepath.Join(repo, ".git", "worktrees", "wt", "HEAD")
	headOrig, _ := os.ReadFile(headFile)
	os.WriteFile(headFile, []byte("ref: refs/heads/victim\n"), 0o644)
	os.WriteFile(filepath.Join(wt, "bot-change.txt"), []byte("x"), 0o644)
	mergeErr = worktree.Merge(wtInfo, repo, "probe")
	victimAfter, _ := exec.Command("git", "-C", repo, "rev-parse", "victim").Output()
	check("worktree 的 HEAD 被改到别的分支时宿主不替它提交", mergeErr != nil && string(victimBefore) == string(victimAfter), fmt.Sprintf("merge：%v；victim 未变=%v", mergeErr, string(victimBefore) == string(victimAfter)))
	os.WriteFile(headFile, headOrig, 0o644)
	os.Remove(filepath.Join(wt, "bot-change.txt"))
	sbAgain, err := a.Sandboxes.Open(ctx, sandbox.Policy{BotID: "weekly-report", CardID: "card-1", Worktree: wt, Repo: repo}, nil)
	check("改回后同一卡片能重新打开", err == nil, fmt.Sprint(err))
	if sbAgain != nil {
		sbAgain.Close()
	}

	// --- "*" still keeps away from this device and its local networks ---
	sbAny, err := a.Sandboxes.Open(ctx, sandbox.Policy{BotID: "weekly-report", CardID: "card-3", Network: []string{"*"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, _ = sbAny.Exec(ctx, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", fmt.Sprintf(`curl -sS -m 10 -o /dev/null -w '%%{http_code}' http://127.0.0.1:%s/any; echo; curl -sS -m 10 -o /dev/null -w '%%{http_code}' http://localhost:%s/any`, plainPort, plainPort)}})
	_, anyHit := hits.Load("127.0.0.1:" + plainPort)
	codes := strings.Fields(res.Stdout)
	check("白名单为 * 时 IP 字面量和 localhost 都连不到本机", len(codes) == 2 && codes[0] == "502" && codes[1] == "502" && !anyHit, "HTTP "+short(res.Stdout))
	sbAny.Close()

	// --- the same through the user's upstream proxy (no NO_PROXY bypass) ---
	// The upstream is trusted, the targets it is handed are not.
	upHits := 0
	var upMu sync.Mutex
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		upMu.Lock()
		upHits++
		upMu.Unlock()
		if req.Method == http.MethodConnect {
			c, err := net.Dial("tcp", req.Host)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			cl, buf, _ := w.(http.Hijacker).Hijack()
			cl.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			go func() { io.Copy(c, buf); c.Close() }()
			io.Copy(cl, c)
			cl.Close()
			return
		}
		out := req.Clone(req.Context())
		out.RequestURI = ""
		resp, err := http.DefaultTransport.RoundTrip(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	defer upstream.Close()
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	empty := ""
	st.NetworkProxy = netproxy.Settings{Mode: "manual", URL: upstream.URL, NoProxy: &empty}
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	hits.Delete("127.0.0.1:" + plainPort)
	hits.Delete("localhost:" + plainPort)
	hits.Delete("127.0.0.1:" + tlsPort)
	hits.Delete("localhost:" + tlsPort)
	sbUp, err := a.Sandboxes.Open(ctx, sandbox.Policy{BotID: "weekly-report", CardID: "card-4", Network: []string{"*"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, _ = sbUp.Exec(ctx, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", fmt.Sprintf(`curl -sS -m 10 -o /dev/null -w '%%{http_code}' http://127.0.0.1:%s/up; echo; curl -sS -m 10 -o /dev/null -w '%%{http_code}' http://localhost:%s/up; echo; curl -sS -k -m 10 -o /dev/null -w '%%{http_code}' https://127.0.0.1:%s/up; echo; curl -sS -k -m 10 -o /dev/null -w '%%{http_code}' https://localhost:%s/up`, plainPort, plainPort, tlsPort, tlsPort)}})
	_, upIP := hits.Load("127.0.0.1:" + plainPort)
	_, upName := hits.Load("localhost:" + plainPort)
	_, upTLSIP := hits.Load("127.0.0.1:" + tlsPort)
	_, upTLSName := hits.Load("localhost:" + tlsPort)
	codes = strings.Fields(res.Stdout)
	upMu.Lock()
	refusedHits := upHits
	upMu.Unlock()
	check("经上游代理时白名单 * 仍连不到本机（HTTP 与 HTTPS CONNECT，IP 与 localhost）",
		len(codes) == 4 && codes[0] == "502" && codes[1] == "502" && codes[2] != "200" && codes[3] != "200" && !upIP && !upName && !upTLSIP && !upTLSName && refusedHits == 0,
		fmt.Sprintf("HTTP %s；上游收到 %d 个请求", strings.Join(codes, " "), refusedHits))
	sbUp.Close()
	sbUpOK, err := a.Sandboxes.Open(ctx, sandbox.Policy{BotID: "weekly-report", CardID: "card-5", Network: []string{"localhost"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, _ = sbUpOK.Exec(ctx, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", fmt.Sprintf(`curl -sS -m 10 http://localhost:%s/up-ok; echo; curl -sS -k -m 10 https://localhost:%s/up-ok`, plainPort, tlsPort)}})
	upMu.Lock()
	okHits := upHits - refusedHits
	upMu.Unlock()
	check("按名字列进白名单的本机服务经上游代理照常可达", strings.Count(res.Stdout, "hello from localhost") == 2 && okHits == 2, fmt.Sprintf("%s；上游收到 %d 个请求", short(res.Stdout+res.Stderr), okHits))
	sbUpOK.Close()
	st.NetworkProxy = netproxy.Settings{}
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}

	// --- wall-clock limit ---
	endedOnce.Add(1)
	sb2, err := a.Sandboxes.Open(ctx, sandbox.Policy{BotID: "weekly-report", CardID: "card-2", WallTime: 2 * time.Second},
		func(st sandbox.Status) { ended = st; endedOnce.Done() })
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res, err = sb2.Exec(ctx, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", "/bin/sleep 61.37 & /bin/sleep 60.73; echo never"}})
	took := time.Since(start)
	endedOnce.Wait()
	check("超时被杀", err == nil && res.Killed && took < 15*time.Second && !strings.Contains(res.Stdout, "never"), fmt.Sprintf("用时 %s，exit=%d", took.Round(100*time.Millisecond), res.ExitCode))
	check("卡片标失败并写明原因", ended.State == "failed" && strings.Contains(ended.Reason, "超过墙钟上限 2 秒") && res.Reason == ended.Reason, "onEnd: "+ended.State+"："+ended.Reason)
	time.Sleep(300 * time.Millisecond)
	ps, _ = exec.Command("ps", "-axo", "pid,ppid,stat,etime,command").Output()
	var left []string
	for _, l := range strings.Split(string(ps), "\n") {
		// Only the sleep processes themselves, not a shell whose command line
		// happens to mention them.
		if f := strings.Fields(l); len(f) >= 6 && strings.HasSuffix(f[4], "sleep") && (f[5] == "61.37" || f[5] == "60.73") {
			left = append(left, strings.TrimSpace(l))
		}
	}
	check("超时后沙盒里的进程都已结束", len(left) == 0, "ps 里没有 sleep 60.73/61.37（用不常见的时长，免得把本机别的 sleep 算进来）"+strings.Join(left, "; "))
	_, err = sb2.Exec(ctx, sandbox.ExecRequest{Argv: []string{"true"}})
	check("失败后不再接受命令", err != nil && strings.Contains(err.Error(), "超过墙钟上限"), fmt.Sprint(err))

	// --- the run record ---
	rec, _ := os.ReadFile(sb.RecordPath())
	rec2, _ := os.ReadFile(sb2.RecordPath())
	all := string(rec) + string(rec2)
	check("运行记录里只有记号、没有密钥原文", strings.Contains(all, marker) && !strings.Contains(all, secret), filepath.Base(sb.RecordPath()))
	check("运行记录写明网络放行与拒绝", recordHas(all, `"host":"127.0.0.1"`, `"allowed":false`) && recordHas(all, `"host":"localhost"`, `"allowed":true`), "network 事件")
	check("运行记录写明失败原因", strings.Contains(string(rec2), `"state":"failed"`) && strings.Contains(string(rec2), "超过墙钟上限"), "end 事件")
	if strings.Contains(os.Getenv("ALCOVE_E2E_SHOW_RECORD"), "1") {
		t.Log(all)
	}
}

func check2(r *report, name string, ok bool, detail string) bool {
	var err error
	if !ok {
		err = fmt.Errorf("assertion failed")
	}
	r.step(name, err, detail)
	return ok
}

// recordHas reports whether one line of the run record has every part.
func recordHas(rec string, parts ...string) bool {
	for _, line := range strings.Split(rec, "\n") {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(line, p)
		}
		if ok && line != "" {
			return true
		}
	}
	return false
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func mustPort(t *testing.T, raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
