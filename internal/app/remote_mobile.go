package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
)

var errMobileRole = errors.New("这项操作需要完全控制权限")
var mobileEdits sync.Mutex

type mobileRequest struct {
	WorkspaceID string   `json:"workspaceId"`
	Path        string   `json:"path"`
	Query       string   `json:"query"`
	Text        *string  `json:"text"`
	Revision    string   `json:"revision"`
	Paths       []string `json:"paths"`
	Message     string   `json:"message"`
	Confirmed   bool     `json:"confirmed"`
	Number      int      `json:"number"`
	Head        string   `json:"head"`
	Base        string   `json:"base"`
	Branch      string   `json:"branch"`
	Strategy    string   `json:"strategy"`
	Bot         string   `json:"bot"`
	ID          string   `json:"id"`
	Paused      *bool    `json:"paused"`
	Name        string   `json:"name"`
	Signature   string   `json:"signature"`
	Soul        string   `json:"soul"`

	SkillChanges map[string]bool `json:"skillChanges"`
	// Audio is mono 16 kHz PCM, 16-bit little endian.
	Audio []byte `json:"audio"`
}

type mobileResult = map[string]any

func (a *App) handleMobileRequest(ctx context.Context, peer mesh.TrustedPeer, method string, raw json.RawMessage) (any, bool, error) {
	if out, ok, err := a.handleActivityRequest(ctx, peer, method, raw); ok {
		return out, true, err
	}
	switch method {
	case mesh.MethodTaskSendFiles:
		if peer.Role != mesh.RoleFull {
			return nil, true, errMobileRole
		}
		out, err := a.HandleRemoteRequest(ctx, peer, mesh.MethodTaskSend, raw)
		return out, true, err
	case mesh.MethodFilesList, mesh.MethodFilesSearch, mesh.MethodFilesRead, mesh.MethodFilesWrite,
		mesh.MethodGitStatus, mesh.MethodGitStage, mesh.MethodGitCommit, mesh.MethodGitPush,
		mesh.MethodPRList, mesh.MethodPRMerge, mesh.MethodAutomationList, mesh.MethodAutomationPause,
		mesh.MethodBotList, mesh.MethodBotSkills, mesh.MethodBotSave, mesh.MethodUsage,
		mesh.MethodVoiceStatus, mesh.MethodVoiceTranscribe:
	default:
		return nil, false, nil
	}
	if peer.Role != mesh.RoleFull && (peer.Role != mesh.RoleReadOnly || !mesh.IsReadOnlyMethod(method)) {
		return nil, true, errMobileRole
	}
	var r mobileRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, true, err
		}
	}
	out, err := a.mobileCall(ctx, method, r)
	return out, true, err
}

func (a *App) mobileCall(ctx context.Context, method string, r mobileRequest) (any, error) {
	switch method {
	case mesh.MethodUsage:
		return a.UsageReport(), nil
	case mesh.MethodVoiceStatus, mesh.MethodVoiceTranscribe:
		return a.mobileVoice(ctx, method, r)
	case mesh.MethodAutomationList:
		return mobileResult{"automations": a.Automations()}, nil
	case mesh.MethodAutomationPause:
		return mobileResult{"ok": true}, a.mobilePause(r)
	case mesh.MethodBotList:
		list, err := a.Bots.List()
		rows := []mobileResult{}
		for _, b := range list {
			if b.Source != bots.SourceSelf {
				continue
			}
			row, err := mobileBot(b)
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
		}
		return mobileResult{"bots": rows}, err
	case mesh.MethodBotSkills:
		p, err := a.mobileBotSkillPage(r.ID)
		if err != nil {
			return nil, err
		}
		selected := botSkillNames(p.Skills)
		rows := make([]mobileResult, 0, len(p.SkillOptions))
		for _, sk := range p.SkillOptions {
			rows = append(rows, mobileResult{"name": sk.Name, "description": chatClip(sk.Description, 240),
				"scope": sk.Scope, "plugin": sk.Plugin, "selected": slices.Contains(selected, sk.Name), "available": sk.Enabled})
		}
		return mobileResult{"skills": rows}, nil
	case mesh.MethodBotSave:
		return a.mobileSaveBot(r)
	}
	w, err := a.Workspaces.Find(r.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if w.OwnerName() != workspace.Personal {
		return nil, errors.New("只支持个人项目")
	}
	switch method {
	case mesh.MethodFilesList, mesh.MethodFilesRead, mesh.MethodFilesSearch, mesh.MethodFilesWrite:
		return mobileFiles(ctx, w.Dir, method, r)
	case mesh.MethodPRList, mesh.MethodPRMerge:
		var gh string
		var env []string
		lc := sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir}
		for _, e := range a.Sidecars.LaunchHooks(ctx, lc).EnvBy {
			if gh = envValue(e, GitHubCLIEnv); gh != "" {
				env = e
				break
			}
		}
		if gh == "" {
			gh = userGH(ctx)
		}
		return mobilePR(ctx, w.Dir, gh, env, method, r)
	default:
		return mobileGit(ctx, w.Dir, method, r, a.projectOptions(w.ID).GitConfig()...)
	}
}

// Four minutes of sound, the longest recording a phone sends: about as much
// as its attachments may hold.
const mobileAudioLimit = 4 * 60 * 2 * speech.SampleRate

// mobileVoice recognizes a phone's recording the way this computer does its
// own, so it goes nowhere the user has not agreed to here.
func (a *App) mobileVoice(ctx context.Context, method string, r mobileRequest) (any, error) {
	cfg, err := a.Voice()
	if err != nil {
		return nil, err
	}
	if method == mesh.MethodVoiceStatus {
		out := mobileResult{"ready": true, "cloud": cfg.Normalized().Engine == speech.EngineOpenAI}
		if err := a.mobileVoiceReady(cfg); err != nil {
			out["ready"], out["reason"] = false, err.Error()
		}
		return out, nil
	}
	if err := a.mobileVoiceReady(cfg); err != nil {
		return nil, err
	}
	if len(r.Audio) > mobileAudioLimit {
		return nil, errors.New("录音太长，请分段说")
	}
	name := ""
	if w, err := a.Workspaces.Find(r.WorkspaceID); err == nil {
		name = w.Name
	}
	res, err := a.TranscribeSpeech(ctx, speech.DecodePCM16LE(r.Audio), name, nil)
	if err != nil {
		return nil, err
	}
	return mobileResult{"text": res.Text}, nil
}

func (a *App) mobileVoiceReady(cfg speech.Settings) error {
	if !cfg.Enabled {
		return errors.New("电脑上没有打开语音输入，请先在电脑的语音设置里打开")
	}
	return a.SpeechReady(cfg)
}

func mobileRevision(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// Only regular, visible files in a registered project. Never traverse a link,
// including links to other directories in the same project.
func mobilePath(p string) bool {
	if !fs.ValidPath(p) || !filepath.IsLocal(p) || strings.ContainsAny(p, "\\:\x00\r\n") {
		return false
	}
	for _, s := range strings.Split(p, "/") {
		if strings.HasPrefix(s, ".") {
			return false
		}
	}
	return true
}

func mobileStat(root *os.Root, p string) (fs.FileInfo, error) {
	if !mobilePath(p) {
		return nil, fs.ErrInvalid
	}
	var fi fs.FileInfo
	var err error
	prefix := ""
	for _, s := range strings.Split(p, "/") {
		prefix = filepath.Join(prefix, s)
		fi, err = root.Lstat(prefix)
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() && !fi.Mode().IsRegular() {
			return nil, fs.ErrPermission
		}
	}
	return fi, nil
}

func mobileRead(root *os.Root, p string, limit int64) ([]byte, error) {
	fi, err := mobileStat(root, p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > limit {
		return nil, errors.New("文件过大或无法预览")
	}
	f, err := root.Open(filepath.FromSlash(p))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("文件过大")
	}
	return data, err
}

func mobileFiles(ctx context.Context, dir, method string, r mobileRequest) (any, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if method == mesh.MethodFilesList || method == mesh.MethodFilesSearch {
		return mobileBrowse(ctx, root, r, method == mesh.MethodFilesSearch)
	}
	if method == mesh.MethodFilesWrite {
		mobileEdits.Lock()
		defer mobileEdits.Unlock()
	}
	data, err := mobileRead(root, r.Path, 6<<20)
	if err != nil {
		return nil, err
	}
	rev := mobileRevision(data)
	isText := utf8.Valid(data) && !bytes.ContainsRune(data, 0) && len(data) <= 1<<20
	if method == mesh.MethodFilesRead {
		if isText {
			return mobileResult{"revision": rev, "text": string(data)}, nil
		}
		typ := http.DetectContentType(data)
		if strings.HasPrefix(typ, "image/") || typ == "application/pdf" {
			return mobileResult{"revision": rev, "mime": typ, "data": data}, nil
		}
		return nil, errors.New("支持 1 MB 内的 UTF-8 文本、6 MB 内的图片或 PDF")
	}
	if !isText || r.Text == nil || len(*r.Text) > 1<<20 || strings.ContainsRune(*r.Text, 0) {
		return nil, errors.New("只能保存 1 MB 内的文本")
	}
	if rev != r.Revision {
		return nil, errors.New("文件已在电脑上更改，请重新打开后再编辑")
	}
	name := filepath.FromSlash(r.Path)
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	tmp := filepath.Join(filepath.Dir(name), ".alcove-"+shortRandHex(12))
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer root.Remove(tmp)
	_, err = f.WriteString(*r.Text)
	if err == nil {
		err = f.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return nil, err
	}
	current, err := mobileRead(root, r.Path, 1<<20)
	if err != nil || !bytes.Equal(data, current) {
		return nil, errors.New("文件已更改，未保存")
	}
	if err = root.Rename(tmp, name); err != nil {
		return nil, err
	}
	return mobileResult{"revision": mobileRevision([]byte(*r.Text))}, nil
}

func mobileBrowse(ctx context.Context, root *os.Root, r mobileRequest, search bool) (any, error) {
	start := r.Path
	if start == "" {
		start = "."
	} else if info, err := mobileStat(root, start); err != nil || !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	q := strings.ToLower(strings.TrimSpace(r.Query))
	if search && (q == "" || len(q) > 512) {
		return nil, fs.ErrInvalid
	}
	rows := []mobileResult{}
	var count int
	budget := int64(32 << 20)
	truncated := false
	err := fs.WalkDir(root.FS(), start, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == start {
			return err
		}
		if err != nil {
			return nil
		}
		count++
		if count > 20000 || len(rows) >= 500 {
			truncated = true
			return fs.SkipAll
		}
		if !mobilePath(p) || d.Type()&fs.ModeSymlink != 0 || search && d.IsDir() && d.Name() == "node_modules" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || (!d.IsDir() && !info.Mode().IsRegular()) {
			return nil
		}
		row := mobileResult{"path": p, "directory": d.IsDir(), "size": info.Size()}
		if !search || strings.Contains(strings.ToLower(d.Name()), q) {
			rows = append(rows, row)
		} else if !d.IsDir() && info.Size() <= 512<<10 {
			if budget < info.Size() {
				truncated = true
				return nil
			}
			budget -= info.Size()
			if data, e := mobileRead(root, p, 512<<10); e == nil && utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
				lower := bytes.ToLower(data)
				if i := bytes.Index(lower, []byte(q)); i >= 0 {
					row["line"] = 1 + bytes.Count(lower[:i], []byte("\n"))
					rows = append(rows, row)
				}
			}
		}
		if !search && d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	return mobileResult{"entries": rows, "truncated": truncated}, err
}

func (a *App) mobileAttachments(text string, files []mesh.MobileAttachment) (string, error) {
	total := 0
	for _, f := range files {
		total += len(f.Data)
		if len(files) > 10 || total > 8<<20 || len(f.Name) > 200 || !mobilePath(f.Name) || path.Base(f.Name) != f.Name {
			return "", errors.New("附件名称无效或超过 10 个、合计 8 MB 的限制")
		}
	}
	if strings.TrimSpace(text) == "" {
		text = "请看附件。"
	}
	text += "\n\n[附件：已复制到下面的路径，用读取文件工具查看]"
	dir := filepath.Join(a.Layout.Root, "attachments", shortRandHex(16))
	for i, f := range files {
		dst := filepath.Join(dir, strconv.Itoa(i), f.Name)
		if err := fsutil.WriteFile(dst, f.Data, 0600); err != nil {
			return "", err
		}
		text += "\n- " + dst
	}
	return text, nil
}

// Git porcelain -z has unquoted names. Disable renames so both sides of a
// move remain independently addressable. Never pass a shell or a pathspec.
func mobileGit(ctx context.Context, dir, method string, r mobileRequest, config ...string) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var privateIndex string
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "git", slices.Concat([]string{"--literal-pathspecs", "-c", "core.fsmonitor=false"}, config, args)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
		if privateIndex != "" {
			cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+privateIndex)
		}
		return cmd
	}
	failed := func(err error) error {
		return fmt.Errorf("Git 操作失败，请在电脑上检查仓库、分支和凭据：%w", err)
	}
	run := func(args ...string) (string, error) {
		out, err := command(args...).Output()
		if err != nil {
			return "", failed(err)
		}
		if len(out) > 4<<20 {
			return "", errors.New("改动太多，请在电脑上查看")
		}
		return string(out), nil
	}
	repo := mobileRepo{run: run, stream: func(w io.Writer, args ...string) error {
		cmd := command(args...)
		cmd.Stdout = w
		if err := cmd.Run(); err != nil {
			return failed(err)
		}
		return nil
	}}
	prefix, err := run("rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prefix) != "" {
		return nil, errors.New("请打开 Git 仓库根目录")
	}
	switch method {
	case mesh.MethodGitStatus:
		branch, revision, err := repo.indexVersion()
		if err != nil {
			return nil, err
		}
		raw, err := run("status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
		if err != nil {
			return nil, err
		}
		if err = repo.checkIndex(branch, revision); err != nil {
			return nil, err
		}
		rows := []mobileResult{}
		for item := range strings.SplitSeq(raw, "\x00") {
			if !utf8.ValidString(item) {
				return nil, errors.New("文件名无法显示，请在电脑上提交")
			}
			if len(item) < 4 {
				continue
			}
			rows = append(rows, mobileResult{"path": item[3:], "status": item[:2]})
		}
		return mobileResult{"branch": branch, "revision": revision, "files": rows}, nil
	case mesh.MethodGitStage:
		if len(r.Paths) == 0 || len(r.Paths) > 500 {
			return nil, fs.ErrInvalid
		}
		for _, p := range r.Paths {
			if !fs.ValidPath(p) || p == "." || !filepath.IsLocal(p) || strings.ContainsAny(p, "\\\x00") {
				return nil, fs.ErrInvalid
			}
		}
		_, err = run(append([]string{"add", "--"}, r.Paths...)...)
	case mesh.MethodGitCommit:
		if strings.TrimSpace(r.Message) == "" || len(r.Message) > 8192 {
			return nil, fs.ErrInvalid
		}
		// Commit from a private copy. A concurrent add after validation
		// must not slip into the commit or be lost from the real index.
		index, e := run("rev-parse", "--path-format=absolute", "--git-path", "index")
		if e != nil {
			return nil, e
		}
		src, e := os.Open(strings.TrimSuffix(index, "\n"))
		if e != nil {
			return nil, e
		}
		defer src.Close()
		tmp, e := os.CreateTemp("", "alcove-mobile-index-*")
		if e != nil {
			return nil, e
		}
		defer os.Remove(tmp.Name())
		_, e = io.Copy(tmp, src)
		closeErr := tmp.Close()
		if e != nil || closeErr != nil {
			return nil, errors.Join(e, closeErr)
		}
		privateIndex = tmp.Name()
		if err = repo.checkIndex(r.Branch, r.Revision); err != nil {
			return nil, err
		}
		_, err = run("commit", "-m", r.Message)
	case mesh.MethodGitPush:
		if !r.Confirmed {
			return nil, errors.New("请确认推送")
		}
		branch, e := run("branch", "--show-current")
		if e != nil || strings.TrimSpace(branch) == "" || strings.TrimSpace(branch) != r.Head {
			return nil, errors.New("分支已改变，请刷新")
		}
		_, err = run("push", "origin", "HEAD:refs/heads/"+r.Head)
	default:
		return nil, fs.ErrInvalid
	}
	return mobileResult{"ok": true}, err
}

func mobilePR(ctx context.Context, dir, gh string, env []string, method string, r mobileRequest) (any, error) {
	if gh == "" {
		return nil, errors.New("找不到电脑上的 GitHub CLI")
	}
	if method == mesh.MethodPRMerge {
		_, err := hex.DecodeString(r.Head)
		if !r.Confirmed || r.Base == "" || r.Number < 1 || len(r.Head) != 40 || err != nil {
			return nil, errors.New("请确认要合并的 PR 和版本")
		}
		switch r.Strategy {
		case "merge", "squash", "rebase":
		default:
			return nil, fs.ErrInvalid
		}
		raw, err := runCLI(ctx, gh, env, dir, "pr", "view", strconv.Itoa(r.Number), "--json", "headRefOid,baseRefName")
		var current struct{ HeadRefOid, BaseRefName string }
		if err != nil || json.Unmarshal([]byte(raw), &current) != nil || current.HeadRefOid != r.Head || current.BaseRefName != r.Base {
			return nil, errors.New("无法确认 PR 最新提交和目标分支，请刷新后重新确认")
		}
		_, err = runCLI(ctx, gh, env, dir, "pr", "merge", strconv.Itoa(r.Number), "--"+r.Strategy, "--match-head-commit", r.Head)
		if err != nil {
			return nil, errors.New("合并失败，请检查 PR 最新提交、检查状态和权限")
		}
		return mobileResult{"ok": true}, nil
	}
	raw, err := runCLI(ctx, gh, env, dir, "pr", "list", "--state", "open", "--limit", "50", "--json", "number,title,body,url,headRefName,baseRefName,headRefOid,isDraft,mergeable,reviewDecision")
	if err != nil || !json.Valid([]byte(raw)) || len(raw) > 6<<20 {
		return nil, errors.New("无法读取 PR，请检查电脑上的 GitHub CLI 登录状态与仓库")
	}
	return mobileResult{"prs": json.RawMessage(raw), "checksBase": true}, nil
}

// Keep fields a newer desktop may have added, including nested trigger fields.
// Store one protected pre-edit backup alongside each local configuration file.
func mobilePatch(file string, before []byte, value any) error {
	now, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if !bytes.Equal(before, now) {
		return errors.New("设置已改变，请刷新")
	}
	if err := fsutil.WriteFile(file+".mobile.bak", before, 0600); err != nil {
		return err
	}
	return fsutil.WriteJSON(file, value, 0600)
}

func (a *App) mobilePause(r mobileRequest) error {
	if r.Paused == nil || r.ID == "" {
		return fs.ErrInvalid
	}
	mobileEdits.Lock()
	defer mobileEdits.Unlock()
	file, key := a.automationsPath(), r.Bot
	if !folderlessBot(r.Bot) {
		b, err := a.Bots.Get(r.Bot)
		if err != nil || b.Source == bots.SourceOrg {
			return bots.ErrNotFound
		}
		file, key = filepath.Join(b.Dir, "bot.json"), "triggers"
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err = json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	var rows []map[string]json.RawMessage
	var triggers []bots.Trigger
	if json.Unmarshal(doc[key], &rows) != nil || json.Unmarshal(doc[key], &triggers) != nil {
		return ErrNoSuchAutomation
	}
	for i, tr := range triggers {
		if tr.Kind != "schedule" || triggerID(r.Bot, tr, scheduleIndex(triggers, i)) != r.ID {
			continue
		}
		rows[i]["paused"] = json.RawMessage(strconv.FormatBool(*r.Paused))
		doc[key], err = json.Marshal(rows)
		if err != nil {
			return err
		}
		if err = mobilePatch(file, raw, doc); err != nil {
			return err
		}
		a.botsChanged()
		a.broadcastStateChanged("automations")
		return nil
	}
	return ErrNoSuchAutomation
}

func mobileBot(b bots.Bot) (mobileResult, error) {
	raw, err := os.ReadFile(filepath.Join(b.Dir, "bot.json"))
	if err != nil {
		return nil, err
	}
	soul, err := os.ReadFile(filepath.Join(b.Dir, "SOUL.md"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return mobileResult{"canManageSkills": true, "id": b.ID, "name": b.Name, "signature": b.Signature, "soul": string(soul), "revision": mobileRevision(raw) + mobileRevision(soul)}, nil
}

// Remote edits stay restricted to the owner's self-created bots. Never
// serialize the desktop editor, which includes private notes and paths.
func (a *App) mobileBotSkillPage(id string) (BotSettingsPage, error) {
	b, err := a.managedBot(id)
	if err != nil || b.Source != bots.SourceSelf {
		return BotSettingsPage{}, bots.ErrNotFound
	}
	var p BotSettingsPage
	p.Bot = b
	err = a.loadBotSkills(&p)
	return p, err
}

// Apply only explicit changes, leaving old clients and untouched skill
// references (including the skills/name spelling) alone.
func (a *App) mobileSkillChanges(id string, changes map[string]bool) ([]string, error) {
	p, err := a.mobileBotSkillPage(id)
	if err != nil {
		return nil, err
	}
	matched := 0
	for _, sk := range p.SkillOptions {
		on, changed := changes[sk.Name]
		if !changed || (on && !sk.Enabled) {
			continue
		}
		matched++
		p.SetSkill(sk.Name, on)
	}
	if matched != len(changes) {
		return nil, errors.New("技能已改变，请重新打开助手设置")
	}
	p.Notes, err = a.Bots.Notes(id)
	if err != nil {
		return nil, err
	}
	for _, name := range p.SkippedSkills() {
		if changes[name] {
			return nil, fmt.Errorf("记忆和技能说明超过 64 KB，无法自动加载 %s，请减少选择", name)
		}
	}
	return p.Skills, nil
}

func (a *App) mobileSaveBot(r mobileRequest) (any, error) {
	mobileEdits.Lock()
	defer mobileEdits.Unlock()
	if len(r.Soul) > bots.MaxSoul || strings.TrimSpace(r.Soul) == "" {
		return nil, errors.New("请填写有效的助手指令")
	}
	if r.ID == "" {
		if len(r.SkillChanges) > 0 {
			return nil, errors.New("请先创建助手")
		}
		d := bots.Def{ID: "bot-" + shortRandHex(8), Name: strings.TrimSpace(r.Name), Signature: r.Signature, Source: bots.SourceSelf,
			Brain: bots.Brain{Runtime: "index", Credential: "default", Model: "default"}, Triggers: []bots.Trigger{{Kind: "chat"}, {Kind: "card"}},
			Hands: bots.Hands{Sandbox: true, Devices: "home", Workspaces: "none", Concurrency: 1}}
		b, err := a.PutBot(d, r.Soul)
		if err != nil {
			return nil, err
		}
		return mobileBot(b)
	}
	defer a.useBot(r.ID)()
	b, err := a.Bots.Get(r.ID)
	if err != nil || b.Source != bots.SourceSelf {
		return nil, bots.ErrNotFound
	}
	b.Name, b.Signature = strings.TrimSpace(r.Name), r.Signature
	if err = bots.Validate(b.Def); err != nil {
		return nil, err
	}
	file, soul := filepath.Join(b.Dir, "bot.json"), filepath.Join(b.Dir, "SOUL.md")
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	prev, err := os.ReadFile(soul)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if r.Revision != mobileRevision(raw)+mobileRevision(prev) {
		return nil, errors.New("助手设置已改变，请重新打开")
	}
	var doc map[string]json.RawMessage
	if err = json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if len(r.SkillChanges) > 0 {
		skills, err := a.mobileSkillChanges(b.ID, r.SkillChanges)
		if err != nil {
			return nil, err
		}
		doc["skills"], _ = json.Marshal(skills)
	}
	doc["name"], _ = json.Marshal(b.Name)
	doc["signature"], _ = json.Marshal(b.Signature)
	if err = fsutil.WriteFile(soul+".mobile.bak", prev, 0600); err != nil {
		return nil, err
	}
	if err = mobilePatch(file, raw, doc); err != nil {
		return nil, err
	}
	if err = a.Bots.SetSoul(b.ID, r.Soul); err != nil {
		return nil, errors.Join(err, fsutil.WriteFile(file, raw, 0600))
	}
	a.registryChanged()
	return mobileBot(b)
}
