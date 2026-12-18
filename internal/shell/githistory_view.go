package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/linediff"
)

// gitHistoryState is embedded on Shell so the Git history feature keeps its
// state in its own file.
type gitHistoryState struct {
	gitHistory *gitHistoryOverlayState
	gitFilters map[string]gitFilter
}

type gitHistoryActionKind string

const (
	ghActionCheckout       gitHistoryActionKind = "checkout"
	ghActionCheckoutBranch gitHistoryActionKind = "checkout-branch"
	ghActionCreateBranch   gitHistoryActionKind = "create-branch"
	ghActionCherryPick     gitHistoryActionKind = "cherry-pick"
	ghActionRevert         gitHistoryActionKind = "revert"
)

type gitHistoryPendingAction struct {
	kind       gitHistoryActionKind
	commit     githistory.Commit
	branchRef  *githistory.Ref
	branchName string
}

type gitHistoryOverlayState struct {
	owner    *wsView
	task     *taskView
	readOnly bool
	wsID     string
	title    string
	dir      string

	filter       githistory.FilterMode
	selectedRefs []string
	query        string
	appliedQuery string

	// Ref picker popover state.
	refPickerOpen bool
	refLimit      int
	refQuery      string
	refs          []githistory.Ref
	refsLoading   bool
	refsLoaded    bool
	refsErr       string
	refElsewhere  map[string]bool    // refs checked out in another worktree
	refHomes      map[string]refHome // of those, the ones Alcove can show

	// Paginated commit list & graph rows.
	list         ui.ListState
	cancelPage   context.CancelFunc
	cancelDiff   context.CancelFunc
	pageError    string
	abortConfirm bool
	operationID  string
	seeking      bool
	outsideID    string // a commit to show that the filter hides
	loadedKey    string // listKey of the loaded items
	toTop        bool   // the next frame scrolls the list to its start

	gen          uint64
	loading      bool
	loadingMore  bool
	err          string
	historyToken string
	hasMore      bool
	currentRef   *githistory.Ref
	remoteRef    *githistory.Ref
	items        []githistory.Commit
	rows         []githistory.GraphRow
	inProgressOp string
	inSequencer  bool

	// Selected commit & its loaded diff.
	selectedID  string
	revealID    string
	diffGen     uint64
	diffLoading bool
	diffCommit  string
	diffRes     *githistory.CommitDiffResult
	diffErr     string
	diffShown   map[string]bool
	diffLines   [][]linediff.Line
	diffJump    string
	diffFull    bool // expanded commit diff view

	// Pending confirmed mutation & feedback banner.
	pending     *gitHistoryPendingAction
	actionBusy  bool
	statusMsg   string
	statusLevel string // "ok", "warn", "err"
	copiedID    string
	copiedUntil time.Time

	// Resizable split between graph list and commit inspector.
	detailW float32
}

const (
	ghRowH       float32 = 28
	ghLaneW      float32 = 12
	ghNodeRadius float32 = 3.5
	ghDetailW    float32 = 380
)

// OpenGitHistory opens the Git history overlay for workspace wsID (or its active task directory).
func (s *Shell) OpenGitHistory(wsID string) {
	s.post(func() {
		if v := s.view(wsID); v != nil {
			s.openGitHistory(v, v.tasks[v.current])
		}
	})
}

func (s *Shell) openGitHistoryForCurrent() {
	v := s.pageView()
	if v == nil {
		return
	}
	s.openGitHistory(v, v.tasks[v.current])
}

func (s *Shell) toggleGitHistory() {
	if s.gitHistory != nil && s.gitReview == nil {
		s.closeGitHistory()
		return
	}
	s.openGitHistoryForCurrent()
}

func (s *Shell) openGitHistory(v *wsView, tk *taskView) {
	if v == nil || s.isRemote() || taskDir(v, tk) == "" || s.page != pageWS+v.ws.ID {
		return
	}
	// The conflict page lies over the history; it stays while it has work.
	if g := s.gitReview; g != nil {
		if g.busy || g.dirty() {
			return
		}
		s.gitReview = nil
	}
	if s.gitHistory != nil {
		s.closeGitHistory()
	}
	dir := taskDir(v, tk)
	gh := &gitHistoryOverlayState{
		owner: v, task: tk, readOnly: gitReadOnly(s, v, tk),
		wsID:      v.ws.ID,
		title:     s.wsName(v.ws),
		dir:       dir,
		filter:    githistory.FilterAll,
		diffShown: map[string]bool{},
		detailW:   ghDetailW,
	}
	if filter, ok := s.gitFilters[dir]; ok {
		gh.filter = filter.mode
		gh.selectedRefs = slices.Clone(filter.refs)
	}
	s.diff = nil
	s.gitHistory = gh
	s.reloadGitHistory(gh, false)
	s.loadGitHistoryRefs(gh)
}

func (s *Shell) reloadGitHistory(gh *gitHistoryOverlayState, appendPage bool) {
	if gh == nil || gh.dir == "" {
		return
	}
	if appendPage && (gh.loading || gh.loadingMore || !gh.hasMore) {
		return
	}
	if gh.cancelPage != nil {
		gh.cancelPage()
	}
	ctx, cancel := context.WithCancel(context.Background())
	gh.cancelPage = cancel
	gh.pageError = ""
	gh.abortConfirm = false
	if !appendPage {
		gh.pending = nil
		if s.gitFilters == nil {
			s.gitFilters = map[string]gitFilter{}
		}
		s.gitFilters[gh.dir] = gitFilter{gh.filter, slices.Clone(gh.selectedRefs)}
	}
	gh.gen++
	gen := gh.gen
	dir := gh.dir
	key := gh.listKey()
	depth := 0
	if !appendPage && key == gh.loadedKey {
		depth = len(gh.items)
	}
	opts := githistory.HistoryOptions{
		Filter: gh.filter,
		Refs:   append([]string(nil), gh.selectedRefs...),
		Query:  gh.appliedQuery,
		Limit:  githistory.DefaultLimit,
	}
	if appendPage {
		opts.Skip = len(gh.items)
		opts.HistoryToken = gh.historyToken
		gh.loadingMore = true
		if gh.seeking {
			opts.Limit = githistory.MaxLimit
		}
	} else {
		gh.loading = true
		gh.loadingMore = false
		gh.err = ""
	}
	go func() {
		defer cancel()
		if _, err := githistory.RepoRoot(ctx, dir); err != nil {
			s.post(func() {
				if s.gitHistory != gh || gh.gen != gen {
					return
				}
				gh.loading, gh.loadingMore = false, false
				gh.err = tx(err.Error())
			})
			return
		}
		res, err := githistory.LoadDepth(ctx, dir, opts, depth)
		inProg, opID := githistory.OperationIdentity(ctx, dir)
		inSeq := githistory.SequencerInProgress(ctx, dir)
		s.post(func() {
			if s.gitHistory != gh || gh.gen != gen {
				return
			}
			gh.loading, gh.loadingMore = false, false
			gh.inProgressOp, gh.operationID, gh.inSequencer = inProg, opID, inSeq
			if err != nil {
				gh.seeking = false
				if appendPage {
					gh.pageError = tx(err.Error())
					return
				}
				gh.err = tx(err.Error())
				return
			}
			if res.HistoryChanged {
				gh.historyToken = ""
				s.reloadGitHistory(gh, false)
				return
			}
			if !appendPage && opts.Filter == githistory.FilterRefs && len(res.ResolvedRefs) != len(gh.selectedRefs) {
				// A picked branch or tag is gone: forget it, and fall back to
				// the current branch when none is left.
				gh.selectedRefs = slices.Clone(res.ResolvedRefs)
				if len(gh.selectedRefs) == 0 {
					gh.filter = githistory.FilterHead
					s.reloadGitHistory(gh, false)
					return
				}
				s.gitFilters[gh.dir] = gitFilter{gh.filter, slices.Clone(gh.selectedRefs)}
				key = gh.listKey()
			}
			sameList := key == gh.loadedKey
			gh.loadedKey = key
			gh.err = ""
			gh.currentRef = res.CurrentRef
			gh.remoteRef = res.RemoteRef
			gh.historyToken = res.HistoryToken
			gh.hasMore = res.HasMore
			if appendPage {
				seen := make(map[string]bool, len(gh.items))
				for _, it := range gh.items {
					seen[it.ID] = true
				}
				for _, it := range res.Items {
					if !seen[it.ID] {
						seen[it.ID] = true
						gh.items = append(gh.items, it)
					}
				}
			} else {
				gh.items = res.Items
			}
			gh.rows = githistory.BuildVisibleGraph(gh.items, gh.currentRef, gh.remoteRef, gh.appliedQuery != "")
			if appendPage && opts.Skip == len(gh.items) {
				gh.hasMore = false
			}
			if gh.revealID != "" && gh.findCommit(gh.revealID) != nil {
				gh.selectedID = gh.revealID
				gh.seeking = false
			} else if gh.seeking && gh.hasMore {
				s.reloadGitHistory(gh, true)
				return
			} else if gh.selectedID == "" || gh.findCommit(gh.selectedID) == nil {
				if len(gh.items) > 0 {
					gh.selectedID = gh.items[0].ID
				} else {
					gh.selectedID = ""
				}
			}
			if gh.seeking {
				gh.statusMsg, gh.statusLevel = tx("没有找到这个提交"), "warn"
				gh.seeking = false
			}
			if gh.revealID != "" && gh.findCommit(gh.revealID) == nil {
				if gh.narrowed() {
					gh.outsideID = gh.revealID
				}
				gh.revealID = ""
			}
			if !appendPage && !sameList && gh.revealID == "" {
				gh.toTop = true
			}
			if gh.selectedID != "" && (gh.diffCommit != gh.selectedID || gh.diffErr != "") {
				s.loadGitCommitDiff(gh, gh.selectedID)
			}
		})
	}()
}

func (s *Shell) loadGitHistoryRefs(gh *gitHistoryOverlayState) {
	if gh == nil || gh.dir == "" || gh.refsLoading {
		return
	}
	dir := gh.dir
	gh.refsLoading = true
	gh.refsErr = ""
	places := s.taskPlaces()
	go func() {
		refs, err := githistory.ListRefs(context.Background(), dir, "")
		elsewhere, homes := matchRefHomes(dir, refs, places)
		s.post(func() {
			if s.gitHistory != gh {
				return
			}
			gh.refsLoading = false
			gh.refsLoaded = true
			if err != nil {
				gh.refsErr = tx(err.Error())
				return
			}
			gh.refs = refs
			gh.refElsewhere, gh.refHomes = elsewhere, homes
		})
	}()
}

func (s *Shell) loadGitCommitDiff(gh *gitHistoryOverlayState, commitID string) {
	if gh == nil || gh.dir == "" || commitID == "" {
		return
	}
	dir := gh.dir
	if gh.cancelDiff != nil {
		gh.cancelDiff()
	}
	ctx, cancel := context.WithCancel(context.Background())
	gh.cancelDiff = cancel
	gh.diffGen++
	gen := gh.diffGen
	gh.diffLines = nil
	gh.diffCommit = commitID
	gh.diffLoading = true
	gh.diffRes = nil
	gh.diffErr = ""
	gh.diffShown = map[string]bool{}
	gh.diffJump = ""
	go func() {
		defer cancel()
		res, err := githistory.LoadCommitDiff(ctx, dir, commitID)
		var lines [][]linediff.Line
		if err == nil {
			for _, f := range res.Files {
				if ctx.Err() != nil {
					return
				}
				lines = append(lines, linediff.Patch(f.Text))
			}
		}
		s.post(func() {
			if s.gitHistory != gh || gh.diffCommit != commitID || gh.diffGen != gen {
				return
			}
			gh.diffLoading = false
			if err != nil {
				gh.diffErr = tx(err.Error())
				return
			}
			gh.diffRes = res
			gh.diffLines = lines
		})
	}()
}

func (gh *gitHistoryOverlayState) findCommit(id string) *githistory.Commit {
	for i := range gh.items {
		if gh.items[i].ID == id {
			return &gh.items[i]
		}
	}
	return nil
}

func (s *Shell) selectGitCommit(gh *gitHistoryOverlayState, id string) {
	if gh == nil || id == "" {
		return
	}
	gh.pending = nil
	gh.seeking = false
	gh.selectedID = id
	gh.revealID = ""
	if gh.diffCommit != id {
		s.loadGitCommitDiff(gh, id)
	}
}

func (s *Shell) jumpToGitCommit(gh *gitHistoryOverlayState, id string) {
	if gh == nil || id == "" {
		return
	}
	gh.pending = nil
	gh.revealID = id
	if gh.findCommit(id) != nil {
		s.selectGitCommit(gh, id)
		gh.revealID = id
		return
	}
	gh.seeking = true
	if gh.appliedQuery != "" {
		gh.query, gh.appliedQuery = "", ""
		s.reloadGitHistory(gh, false)
	} else if gh.hasMore {
		s.reloadGitHistory(gh, true)
	} else {
		gh.seeking = false
		gh.revealID = ""
		gh.statusMsg, gh.statusLevel = tx("没有找到这个提交"), "warn"
		if gh.narrowed() {
			gh.outsideID = id
		}
	}
}

func (s *Shell) runGitHistoryAction(gh *gitHistoryOverlayState) {
	if gh == nil || gh.pending == nil || gh.actionBusy {
		return
	}
	if !s.gitActionAllowed(gh) || gh.pending.commit.ID != gh.selectedID {
		return
	}
	p := *gh.pending
	if p.kind == ghActionCreateBranch && !githistory.IsValidNewBranchName(strings.TrimSpace(p.branchName)) {
		return
	}
	gh.pending = nil
	gh.actionBusy = true
	gh.statusMsg, gh.outsideID = "", ""
	dir := gh.dir
	expected, config := gh.currentRef, s.settings.Project(gh.wsID).GitConfig()
	go func() {
		ctx := githistory.WithConfig(context.Background(), config)
		var res githistory.ActionResult
		var err error
		if p.kind != ghActionCreateBranch && !githistory.HeadMatches(ctx, dir, expected) {
			res = githistory.ActionResult{Outcome: githistory.OutcomeRefused, Message: tx("当前分支或提交已变化，请核对后重新确认")}
		} else {
			switch p.kind {
			case ghActionCheckout:
				res, err = githistory.CheckoutCommit(ctx, dir, p.commit.ID)
			case ghActionCheckoutBranch:
				if p.branchRef != nil {
					res, err = githistory.CheckoutBranch(ctx, dir, *p.branchRef)
				}
			case ghActionCreateBranch:
				res, err = githistory.CreateBranch(ctx, dir, strings.TrimSpace(p.branchName), p.commit.ID)
			case ghActionCherryPick:
				res, err = githistory.CherryPick(ctx, dir, p.commit.ID)
			case ghActionRevert:
				res, err = githistory.Revert(ctx, dir, p.commit.ID)
			}
		}
		s.post(func() {
			if s.gitHistory != gh {
				s.notice = tx("Git 历史") + " · " + gh.title + " · " + tx(res.Message)
				return
			}
			gh.actionBusy = false
			if err != nil {
				gh.statusLevel = "err"
				gh.statusMsg = tx(err.Error())
			} else {
				switch res.Outcome {
				case githistory.OutcomeLanded:
					gh.statusLevel = "ok"
				case githistory.OutcomeLandedWithWarning, githistory.OutcomeConflicted, githistory.OutcomeEmpty:
					gh.statusLevel = "warn"
				default:
					gh.statusLevel = "err"
				}
				gh.statusMsg = tx(res.Message)
				if res.CommitID != "" {
					gh.selectedID = res.CommitID
					gh.revealID = res.CommitID
					gh.diffCommit = ""
				}
			}
			s.reloadGitHistory(gh, false)
			s.loadGitHistoryRefs(gh)
		})
	}()
}

func (s *Shell) runGitHistorySequencer(gh *gitHistoryOverlayState, abort bool) {
	if gh == nil || gh.actionBusy || (gh.inProgressOp != "cherry-pick" && gh.inProgressOp != "revert") {
		return
	}
	if !s.gitActionAllowed(gh) || (abort && !gh.abortConfirm) {
		return
	}
	gh.abortConfirm = false
	op, opID := gh.inProgressOp, gh.operationID
	dir, config := gh.dir, s.settings.Project(gh.wsID).GitConfig()
	gh.actionBusy = true
	go func() {
		ctx := githistory.WithConfig(context.Background(), config)
		var msg, level string
		if live, id := githistory.OperationIdentity(ctx, dir); live != op || id == "" || id != opID {
			level, msg = "err", tx("当前 Git 操作已变化，请刷新后重新确认")
		} else if abort {
			if err := githistory.AbortOperation(ctx, dir, op); err != nil {
				level, msg = "err", tx(err.Error())
			} else {
				level, msg = "ok", fmt.Sprintf(tx("已中止 %s"), op)
			}
		} else {
			res, err := githistory.ContinueOperation(ctx, dir, op)
			if err != nil {
				level, msg = "err", tx(err.Error())
			} else {
				switch res.Outcome {
				case githistory.OutcomeLanded:
					level = "ok"
				case githistory.OutcomeEmpty, githistory.OutcomeLandedWithWarning:
					level = "warn"
				default:
					level = "err"
				}
				msg = tx(res.Message)
			}
		}
		s.post(func() {
			if s.gitHistory != gh {
				s.notice = tx("Git 历史") + " · " + gh.title + " · " + msg
				return
			}
			gh.actionBusy = false
			gh.statusLevel, gh.statusMsg = level, msg
			s.reloadGitHistory(gh, false)
			s.loadGitHistoryRefs(gh)
		})
	}()
}

func (s *Shell) explainGitCommit(gh *gitHistoryOverlayState, c githistory.Commit) {
	if gh == nil {
		return
	}
	v := s.view(gh.wsID)
	if v == nil {
		return
	}
	if gh != s.gitHistory || !s.gitHistoryCurrent() || !githistory.IsFullOID(c.ID) {
		return
	}
	prompt := explainCommitPrompt(c)
	if strings.HasPrefix(v.draftRuntime, draftTerminal) {
		gh.statusMsg, gh.statusLevel = tx("请先在新任务中选择对话助手，再解释提交。"), "warn"
		return
	}
	s.closeGitHistory()
	s.newTask(v.ws.ID)
	s.send(v, nil, prompt)
	if v.current == "" && v.err != "" && v.draft == "" {
		setDraft(&v.draft, prompt)
	}
}

func (s *Shell) copyCommitHash(gh *gitHistoryOverlayState, c githistory.Commit) {
	s.copyText(c.ID)
	if gh != nil {
		gh.copiedID = c.ID
		gh.copiedUntil = s.nowT().Add(1500 * time.Millisecond)
		gh.statusLevel = "ok"
		gh.statusMsg = tx("已复制提交哈希 ") + c.ShortID
	}
}

func gitGraphLaneColor(t *ui.Theme, pal *palette, col githistory.LaneColor) ui.Color {
	switch col {
	case githistory.ColorHead, githistory.ColorLane4:
		return t.Accent
	case githistory.ColorRemote, githistory.ColorLane1:
		return pal.done
	case githistory.ColorBase, githistory.ColorLane2:
		return pal.waiting
	case githistory.ColorLane3:
		return t.Danger
	case githistory.ColorLane0: // the first side branch must not look like HEAD
		return t.Accent.Mix(t.Danger, 0.5)
	case githistory.ColorLane5:
		return t.Accent.Mix(pal.done, 0.5)
	case githistory.ColorLane6:
		return pal.waiting.Mix(t.Danger, 0.5)
	case githistory.ColorLane7:
		return pal.done.Mix(pal.waiting, 0.5)
	default:
		return t.TextMuted
	}
}

func gitHistoryActionTitle(kind gitHistoryActionKind) string {
	switch kind {
	case ghActionCheckout:
		return txAs("检出提交", "noun")
	case ghActionCheckoutBranch:
		return txAs("切换分支", "noun")
	case ghActionCreateBranch:
		return txAs("创建分支", "noun")
	case ghActionCherryPick:
		return "Cherry-pick"
	case ghActionRevert:
		return "Revert"
	default:
		return txAs("确认操作", "noun")
	}
}

func (s *Shell) gitHistoryOverlay(c *ui.Context, pal *palette) {
	gh := s.gitHistory
	if gh == nil {
		return
	}
	t := c.Theme()

	pageHeader(c, pal, head{
		mark:    func() { headIcon(c, icBranch) },
		parents: []crumb{{label: gh.title, open: func() { s.closeGitHistory() }}},
		title:   tx("Git 历史"),
		actions: func() {
			if gh.loading || gh.loadingMore || gh.actionBusy {
				ui.Spinner(c).Size(13, 13).TextColor(pal.running)
			}
			if gh.diffFull {
				if button(c, btnSecondary, tx("返回提交图")).Clicked() {
					gh.diffFull = false
				}
			}
			if usableButton(c, btnSecondary, tx("刷新"), !gh.loading && !gh.actionBusy).Clicked() {
				s.reloadGitHistory(gh, false)
				s.loadGitHistoryRefs(gh)
			}
			if iconButton(c, pal, icClose, tx("关闭"), false).Clicked() {
				s.closeGitHistory()
			}
		},
	})

	if gh.err != "" {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icAlert, t.Danger, tx("无法读取 Git 历史"), gh.err, func() {
				if button(c, btnSecondary, tx("重试")).Clicked() {
					s.reloadGitHistory(gh, false)
				}
			})
		})
		return
	}

	// Toolbar: ref filter + commit search.
	s.gitHistoryToolbar(c, pal, gh)

	// In-progress conflict banner (cherry-pick / revert).
	if gh.inProgressOp == "cherry-pick" || gh.inProgressOp == "revert" {
		ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).Background(pal.waitFill).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Icon(c, icAlert).Size(14, 14).TextColor(pal.waiting).Shrink(0)
			ui.Text(c, fmt.Sprintf(tx("当前有进行中的 %s（可能存在未解决冲突）"), gh.inProgressOp)).
				FontSize(12.5).TextColor(t.Text).Grow(1).MinWidth(0)
			if gh.abortConfirm {
				abortNote := tx("中止会丢弃冲突解决进度。")
				if gh.inSequencer {
					abortNote = tx("中止会回到整个序列开始之前，已经落下的提交也会撤掉。")
				}
				ui.Text(c, abortNote).FontSize(12).TextColor(t.Danger)
				if smallButton(c, btnDanger, tx("确认中止")).Clicked() {
					s.runGitHistorySequencer(gh, true)
				}
				if smallButton(c, btnGhost, tx("取消")).Clicked() {
					gh.abortConfirm = false
				}
			} else {
				if smallUsableButton(c, btnPrimary, tx("继续"), !gh.blocked()).Clicked() {
					s.runGitHistorySequencer(gh, false)
				}
				if smallUsableButton(c, btnDanger, tx("中止"), !gh.blocked()).Clicked() {
					gh.abortConfirm = true
					gh.pending = nil
				}
			}
		})
	}

	// Status feedback banner.
	if gh.statusMsg != "" {
		bg := pal.done.Alpha(0.1)
		fg := pal.done
		switch gh.statusLevel {
		case "warn":
			bg, fg = pal.waitFill, pal.waiting
		case "err":
			bg, fg = t.Danger.Alpha(0.1), t.Danger
		}
		ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).Background(bg).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Text(c, gh.statusMsg).FontSize(12).TextColor(fg).Grow(1).MinWidth(0).Selectable()
			if gh.outsideID != "" {
				if smallUsableButton(c, btnSecondary, tx("在全部分支中查看"), !gh.loading && !gh.actionBusy).Clicked() {
					s.showAllFor(gh, gh.outsideID)
				}
			}
			if smallButton(c, btnGhost, tx("关闭提示")).Clicked() {
				gh.statusMsg, gh.outsideID = "", ""
			}
		})
	}

	if gh.readOnly {
		why := tx("当前工作区或任务为只读，不能执行 Git 写入操作。")
		if gh.owner != nil {
			if w := gitReadOnlyWhy(s, gh.owner, gh.task); w != "" {
				why = w
			}
		}
		ui.Text(c, why).FontSize(12).TextColor(t.TextMuted).Padding(8, 16)
	}
	// Full-width commit diff view when requested.
	if gh.diffFull {
		s.gitHistoryDetailsPane(c, pal, gh, true)
		return
	}

	w := s.sheetW(c)
	right := func() { s.gitHistoryDetailsPane(c, pal, gh, false) }
	if w < 720 {
		ui.Column(c).Grow(1).Basis(0).MinHeight(0).Children(func() { s.gitHistoryGraphList(c, pal, gh, w) })
		ui.Column(c).Grow(1).Basis(0).MinHeight(0).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(right)
		return
	}
	detail := max(float32(320), min(gh.detailW, w-360-sideEdgeW))
	ui.Row(c).Grow(1).Basis(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Children(func() { s.gitHistoryGraphList(c, pal, gh, w-detail-sideEdgeW) })
		edge := ui.Box(c).Key("git-history-edge").Width(sideEdgeW).Shrink(0).Cursor(ui.CursorResizeEW)
		if edge.Hovered() || edge.Dragging() {
			edge.Background(pal.hairline)
		}
		if dx, _, ok := edge.Dragged(); ok {
			gh.detailW = max(float32(320), min(detail-dx, w-360-sideEdgeW))
		}
		ui.Column(c).Width(detail).Shrink(0).MinHeight(0).BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Children(right)
	})
}

func (s *Shell) gitHistoryToolbar(c *ui.Context, pal *palette, gh *gitHistoryOverlayState) {
	t := c.Theme()
	ui.Row(c).Height(44).Shrink(0).Padding(0, 16).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		filterLabel := tx("全部分支")
		switch gh.filter {
		case githistory.FilterHead:
			filterLabel = tx("当前分支")
		case githistory.FilterRefs:
			filterLabel = txn("已选 %d 个引用", len(gh.selectedRefs))
		}
		btn := smallButton(c, btnSecondary, filterLabel)
		if btn.Clicked() {
			gh.refPickerOpen = !gh.refPickerOpen
			gh.refLimit = 80
			if gh.refPickerOpen && !gh.refsLoaded {
				s.loadGitHistoryRefs(gh)
			}
		}
		if gh.refPickerOpen {
			ui.PopoverBase(c, btn, &gh.refPickerOpen, func(panel ui.Element) {
				floatSurface(c, pal, panel.Width(300).Padding(12)).Gap(8).Children(func() {
					ui.Row(c).Gap(8).Children(func() {
						allLvl := btnGhost
						if gh.filter == githistory.FilterAll {
							allLvl = btnPrimary
						}
						if smallButton(c, allLvl, tx("全部分支")).Clicked() {
							gh.filter = githistory.FilterAll
							gh.selectedRefs = nil
							gh.refPickerOpen = false
							s.reloadGitHistory(gh, false)
						}
						headLvl := btnGhost
						if gh.filter == githistory.FilterHead {
							headLvl = btnPrimary
						}
						if smallButton(c, headLvl, tx("当前分支")).Clicked() {
							gh.filter = githistory.FilterHead
							gh.selectedRefs = nil
							gh.refPickerOpen = false
							s.reloadGitHistory(gh, false)
						}
					})
					textField(c, pal, &gh.refQuery, btnS, true).Placeholder(tx("搜索分支或标签…")).Label(tx("搜索引用"))
					if gh.refsLoading {
						ui.Row(c).Padding(8, 0).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).Size(13, 13)
							ui.Text(c, tx("正在加载引用…")).FontSize(12).TextColor(t.TextMuted)
						})
					} else if gh.refsErr != "" {
						ui.Text(c, gh.refsErr).FontSize(12).TextColor(t.Danger)
					} else {
						q := strings.ToLower(strings.TrimSpace(gh.refQuery))
						ui.Scroll(c).MaxHeight(240).Children(func() {
							ui.Column(c).Gap(2).Children(func() {
								shown := 0
								for _, ref := range gh.refs {
									if q != "" && !strings.Contains(strings.ToLower(ref.Name), q) && !strings.Contains(strings.ToLower(ref.ID), q) {
										continue
									}
									shown++
									if shown > gh.refLimit {
										if smallButton(c, btnSecondary, tx("更多引用")).Clicked() {
											gh.refLimit += 80
										}
										break
									}
									ref := ref
									picked := gh.filter == githistory.FilterRefs && slices.Contains(gh.selectedRefs, ref.ID)
									if listRow(c, pal, "ref:"+ref.ID, ref.Name, picked, func() {
										ic := icBranch
										if ref.Category == githistory.RefTag {
											ic = icPin
										}
										ui.Icon(c, ic).Size(12, 12).TextColor(t.TextMuted).Shrink(0)
										ui.Text(c, ref.Name).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
										if picked {
											ui.Icon(c, icCheck).Size(12, 12).TextColor(t.Accent).Shrink(0)
										}
									}) {
										if picked {
											gh.selectedRefs = slices.DeleteFunc(gh.selectedRefs, func(id string) bool { return id == ref.ID })
											if len(gh.selectedRefs) == 0 {
												gh.filter = githistory.FilterAll
											}
										} else if len(gh.selectedRefs) >= 1000 {
											gh.statusLevel, gh.statusMsg = "warn", tx("最多可选择 1000 个引用")
											return
										} else {
											gh.filter = githistory.FilterRefs
											gh.selectedRefs = append(gh.selectedRefs, ref.ID)
										}
										s.reloadGitHistory(gh, false)
									}
								}
								if shown == 0 {
									ui.Text(c, tx("没有匹配的分支或标签")).FontSize(12).TextColor(t.TextMuted).Padding(8, 4)
								}
							})
						})
					}
				})
			})
		}

		// Commit search field.
		ui.Row(c).Grow(1).MinWidth(0).MaxWidth(360).Gap(4).AlignItems(ui.Center).Children(func() {
			in := textField(c, pal, &gh.query, btnS, true).
				Placeholder(tx("搜索提交说明、作者或哈希…")).
				Label(tx("搜索提交")).
				Grow(1).MinWidth(0)
			if in.Submitted() {
				gh.appliedQuery = strings.TrimSpace(gh.query)
				s.reloadGitHistory(gh, false)
			}
			if smallButton(c, btnSecondary, tx("搜索")).Clicked() {
				gh.appliedQuery = strings.TrimSpace(gh.query)
				s.reloadGitHistory(gh, false)
			}
			if gh.query != "" || gh.appliedQuery != "" {
				if smallButton(c, btnGhost, tx("清除")).Clicked() {
					gh.query = ""
					gh.appliedQuery = ""
					s.reloadGitHistory(gh, false)
				}
			}
		})

		ui.Spacer(c)
		if gh.currentRef != nil && s.sheetW(c) > 560 {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, icBranch).Size(13, 13).TextColor(t.TextMuted)
				label := gh.currentRef.Name
				if gh.currentRef.Category == githistory.RefCommit {
					label = tx("分离头指针 ") + gh.currentRef.Name
				}
				ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).SingleLine().MaxWidth(160).Ellipsis("…").Tooltip(label)
			})
		}
	})
}

func (s *Shell) gitHistoryGraphList(c *ui.Context, pal *palette, gh *gitHistoryOverlayState, w float32) {
	t := c.Theme()
	maxLanes := githistory.MaxLanes(gh.rows)
	graphW := max(float32(48), min(w*0.24, float32(maxLanes+1)*ghLaneW))
	refsW := min(float32(136), w*0.25)
	meta := w - graphW - refsW
	spacing := min(ghLaneW, (graphW-12)/float32(max(1, maxLanes-1)))

	// Sticky column header.
	ui.Row(c).Height(28).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Background(pal.code).Children(func() {
		ui.Text(c, tx("分支 / 标签")).FontSize(11.5).FontWeight(600).TextColor(t.TextMuted).Width(refsW).Shrink(0)
		ui.Text(c, tx("提交图")).FontSize(11.5).FontWeight(600).TextColor(t.TextMuted).Width(graphW).Shrink(0)
		ui.Text(c, tx("提交说明")).FontSize(11.5).FontWeight(600).TextColor(t.TextMuted).Grow(1).MinWidth(0)
		if meta >= 340 {
			ui.Text(c, tx("作者")).FontSize(11.5).FontWeight(600).TextColor(t.TextMuted).Width(96).Shrink(0)
		}
		if meta >= 420 {
			ui.Text(c, tx("时间")).FontSize(11.5).FontWeight(600).TextColor(t.TextMuted).Width(76).Shrink(0)
		}
		ui.Box(c).Width(24).Shrink(0)
	})

	if gh.loading && len(gh.rows) == 0 {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Spinner(c).Size(16, 16).TextColor(pal.running)
		})
		return
	}
	if len(gh.rows) == 0 {
		msg := tx("这个仓库还没有提交记录")
		if gh.appliedQuery != "" {
			msg = tx("没有匹配的提交记录")
		}
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			emptyState(c, icBranch, t.TextMuted, msg, "", nil)
		})
		return
	}

	if gh.revealID != "" {
		for i, row := range gh.rows {
			if row.Commit.ID == gh.revealID {
				gh.list.ScrollIntoView(i)
				gh.revealID = ""
				break
			}
		}
	}
	if gh.toTop {
		gh.toTop = false
		gh.list.ScrollTo(0, ui.Start)
	}
	count := len(gh.rows)
	if gh.hasMore {
		_, last := gh.list.Visible()
		if last >= count-2 && gh.pageError == "" {
			s.reloadGitHistory(gh, true)
		}
		count++
	}
	// Rows builds most rows at once, inside View, and the rest as the list is
	// laid out, when View has let go of mu.
	rows, inView := gh.rows, true
	ui.List(c.Key("git-history-list"), &gh.list, count).Grow(1).
		ItemKey(func(i int) any {
			if i >= len(rows) {
				return "more"
			}
			return rows[i].Commit.ID
		}).Rows(func(r ui.ListRow) {
		if !inView {
			s.mu.Lock()
			defer s.mu.Unlock()
		}
		c := r.Context
		if r.Index < len(rows) {
			s.gitHistoryRow(c, pal, gh, rows[r.Index], graphW, refsW, meta, spacing)
			return
		}
		ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			label := tx("加载更多")
			if gh.loadingMore {
				label = tx("正在加载…")
			}
			if smallUsableButton(c, btnSecondary, label, !gh.loadingMore).Clicked() {
				s.reloadGitHistory(gh, true)
			}
			if gh.pageError != "" {
				ui.Text(c, gh.pageError).FontSize(12).TextColor(t.Danger).Grow(1).MinWidth(0)
			}
		})
	})
	inView = false
}

func (s *Shell) gitHistoryRow(c *ui.Context, pal *palette, gh *gitHistoryOverlayState, row githistory.GraphRow, graphW, refsW, meta, spacing float32) {
	t := c.Theme()
	item := row.Commit
	sel := gh.selectedID == item.ID

	r := ui.Row(c).Key("gh:"+item.ID).Height(ghRowH).Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Focusable().Label(item.ShortID + " " + item.Subject).Transition(fade)
	switch {
	case sel:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	if r.Clicked() {
		s.selectGitCommit(gh, item.ID)
	}
	if r.DoubleClicked() {
		gh.diffFull = true
	}
	r.PopoverMenu(func(m *ui.Menu) { s.gitCommitMenu(m, gh, item, row.IsMerge) })

	r.Children(func() {
		// Ref badges column.
		ui.Row(c).Width(refsW).Shrink(0).Gap(4).AlignItems(ui.Center).Clip().Children(func() {
			for idx, ref := range item.References {
				if idx >= refBadgesInline {
					s.gitMoreRefs(c, pal, gh, item, item.References[idx:])
					break
				}
				s.gitHistoryRefBadge(c, pal, gh, item, ref)
			}
		})

		// Vector swimlane graph column.
		ui.Box(c).Size(graphW, ghRowH).Shrink(0).Clip().Draw(func(p *ui.Painter, box ui.Rect) {
			paintGitGraphRow(p, box, t, pal, row, spacing)
		})

		// Commit subject.
		ui.Text(c, item.Subject).FontSize(12.5).TextColor(t.Text).SingleLine().Ellipsis("…").
			Grow(1).MinWidth(0).Tooltip(item.Message)

		if meta >= 340 {
			ui.Text(c, item.Author).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").
				Width(96).Shrink(0)

		}
		if meta >= 420 {
			ts := ""
			if !item.Timestamp.IsZero() {
				ts = when(item.Timestamp)
			}
			ui.Text(c, ts).FontSize(11).TextColor(pal.subtle).SingleLine().Width(76).Shrink(0)

		}
		// Quick row action menu.
		more := smallIconButton(c, pal, icMore, tx("提交操作"))
		more.PopoverMenuButton(func(m *ui.Menu) { s.gitCommitMenu(m, gh, item, row.IsMerge) })
	})
}

func (s *Shell) gitHistoryRefBadge(c *ui.Context, pal *palette, gh *gitHistoryOverlayState, item githistory.Commit, ref githistory.Ref) {
	t := c.Theme()
	isHead := gh.currentRef != nil && ref.ID == gh.currentRef.ID
	tone := t.TextMuted
	if ref.Color != githistory.ColorNone {
		tone = gitGraphLaneColor(t, pal, ref.Color)
	} else if ref.Category == githistory.RefBranch {
		tone = t.Accent
	} else if ref.Category == githistory.RefTag {
		tone = pal.waiting
	}
	bg := tone.Alpha(0.14)
	fg := inkOn(t, tone, bg.Over(pal.content))
	weight := 500
	if isHead {
		bg = tone.Alpha(0.24)
		weight = 600
	}
	b := ui.Row(c).Key("refbadge:"+ref.ID).Height(18).Padding(0, 4).Gap(4).AlignItems(ui.Center).
		Radius(radS).Background(bg).Shrink(1).MinWidth(0).Tooltip(ref.ID)
	what := tx("分支 ")
	if ref.Category == githistory.RefTag {
		what = tx("标签 ")
	}
	b.Cursor(ui.CursorPointer).Focusable().Label(what + ref.Name)
	b.PopoverMenuButton(func(m *ui.Menu) { s.gitRefMenu(m, gh, item, ref) })
	b.Children(func() {
		ui.Text(c, ref.Name).FontSize(10.5).FontWeight(weight).TextColor(fg).SingleLine().Ellipsis("…").MinWidth(0)
	})
}

func paintGitGraphRow(p *ui.Painter, r ui.Rect, t *ui.Theme, pal *palette, row githistory.GraphRow, spacing float32) {
	laneX := func(idx int) float32 {
		return r.X + 6 + spacing*float32(idx)
	}
	topY := r.Y
	midY := r.Y + r.H/2
	botY := r.Y + r.H

	item := row.Commit
	input := row.InputLanes
	output := row.OutputLanes
	circleIdx := row.LaneIndex
	circleCol := gitGraphLaneColor(t, pal, row.NodeColor)

	inputIdx := -1
	for i, n := range input {
		if n.ID == item.ID {
			inputIdx = i
			break
		}
	}

	outIdx := 0
	for i, n := range input {
		col := gitGraphLaneColor(t, pal, n.Color)
		if n.ID == item.ID {
			if i != circleIdx {
				path := new(ui.Path).
					MoveTo(laneX(i), topY).
					QuadTo(laneX(i), midY, laneX(circleIdx), midY)
				p.StrokePath(path, 1.5, col)
			} else if len(item.ParentIDs) > 0 {
				outIdx++
			}
			continue
		}
		if outIdx < len(output) && n.ID == output[outIdx].ID {
			if i == outIdx {
				path := new(ui.Path).MoveTo(laneX(i), topY).LineTo(laneX(i), botY)
				p.StrokePath(path, 1.5, col)
			} else {
				x1, x2 := laneX(i), laneX(outIdx)
				path := new(ui.Path).
					MoveTo(x1, topY).
					LineTo(x1, topY+r.H*0.25).
					QuadTo(x1, midY, (x1+x2)/2, midY).
					QuadTo(x2, midY, x2, topY+r.H*0.75).
					LineTo(x2, botY)
				p.StrokePath(path, 1.5, col)
			}
			outIdx++
		}
	}

	// Merge parent outgoing curves.
	if len(item.ParentIDs) > 1 {
		parentOut := make(map[string]int, len(output))
		for i, n := range output {
			parentOut[n.ID] = i
		}
		for i := 1; i < len(item.ParentIDs); i++ {
			pid := item.ParentIDs[i]
			pIdx, ok := parentOut[pid]
			if !ok {
				continue
			}
			col := gitGraphLaneColor(t, pal, output[pIdx].Color)
			path := new(ui.Path).
				MoveTo(laneX(circleIdx), midY).
				QuadTo(laneX(pIdx), midY, laneX(pIdx), botY)
			p.StrokePath(path, 1.5, col)
		}
	}

	cx := laneX(circleIdx)
	if inputIdx >= 0 {
		inCol := gitGraphLaneColor(t, pal, input[inputIdx].Color)
		path := new(ui.Path).MoveTo(cx, topY).LineTo(cx, midY)
		p.StrokePath(path, 1.5, inCol)
	}
	if len(item.ParentIDs) > 0 {
		path := new(ui.Path).MoveTo(cx, midY).LineTo(cx, botY)
		p.StrokePath(path, 1.5, circleCol)
	}

	switch {
	case row.Kind == githistory.RowHead:
		fillDot(p, cx, midY, ghNodeRadius+2.5, pal.content)
		fillDot(p, cx, midY, ghNodeRadius+1.5, circleCol)
		fillDot(p, cx, midY, 1.6, pal.content)
	case row.IsMerge:
		fillDot(p, cx, midY, ghNodeRadius+1, circleCol)
		fillDot(p, cx, midY, ghNodeRadius-1.5, pal.content)
	default:
		fillDot(p, cx, midY, ghNodeRadius, circleCol)
	}
}

func (s *Shell) gitHistoryDetailsPane(c *ui.Context, pal *palette, gh *gitHistoryOverlayState, full bool) {
	t := c.Theme()
	sel := gh.findCommit(gh.selectedID)
	if sel == nil {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, tx("选择一个提交查看详情与改动")).FontSize(12.5).TextColor(t.TextMuted)
		})
		return
	}
	item := *sel
	isMerge := len(item.ParentIDs) > 1

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		// Inline confirmation strip for destructive / repository-mutating actions.
		if gh.pending != nil {
			s.gitHistoryConfirmStrip(c, pal, gh)
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(16).Gap(12).Children(func() {
				// Subject & body.
				ui.Text(c, item.Subject).FontSize(14).FontWeight(600).TextColor(t.Text).Selectable()

				// Commit action toolbar.
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					if !full {
						if smallButton(c, btnSecondary, tx("查看 Diff")).Clicked() {
							gh.diffFull = true
						}
					}
					if smallUsableButton(c, btnSecondary, tx("检出"), !gh.blocked()).Clicked() {
						gh.pending = &gitHistoryPendingAction{kind: ghActionCheckout, commit: item}
					}
					if smallUsableButton(c, btnSecondary, tx("建分支"), !gh.blocked()).Clicked() {
						gh.pending = &gitHistoryPendingAction{kind: ghActionCreateBranch, commit: item}
					}
					if smallUsableButton(c, btnSecondary, "Cherry-pick", !gh.blocked() && !isMerge).Clicked() {
						gh.pending = &gitHistoryPendingAction{kind: ghActionCherryPick, commit: item}
					}
					if smallUsableButton(c, btnSecondary, "Revert", !gh.blocked() && !isMerge).Clicked() {
						gh.pending = &gitHistoryPendingAction{kind: ghActionRevert, commit: item}
					}
					copyLabel := tx("复制哈希")
					if gh.copiedID == item.ID && s.nowT().Before(gh.copiedUntil) {
						copyLabel = tx("已复制")
					}
					if smallButton(c, btnGhost, copyLabel).Clicked() {
						s.copyCommitHash(gh, item)
					}
					if smallButton(c, btnPrimary, tx("让 Agent 解释")).Clicked() {
						s.explainGitCommit(gh, item)
					}
				})
				if isMerge {
					ui.Text(c, tx("暂不支持在此处 cherry-pick 或 revert 合并提交")).FontSize(11.5).TextColor(t.TextMuted)
				}

				body := strings.TrimSpace(strings.TrimPrefix(item.Message, item.Subject))
				if body != "" {
					ui.Text(c, body).FontSize(12.5).LineHeight(1.5).TextColor(t.Text).Selectable()
				}

				if len(item.References) > 0 {
					ui.Row(c).Gap(4).Wrap().Children(func() {
						for _, ref := range item.References {
							s.gitHistoryRefBadge(c, pal, gh, item, ref)
						}
					})
				}
				// Metadata: author, date, full hash, parents.
				ui.Column(c).Gap(4).Children(func() {
					author := item.Author
					if item.AuthorEmail != "" {
						author += " <" + item.AuthorEmail + ">"
					}
					ui.Text(c, author).FontSize(12).TextColor(t.TextMuted).Selectable()
					if !item.Timestamp.IsZero() {
						ui.Text(c, item.Timestamp.Local().Format("2006-01-02 15:04:05")).FontSize(11.5).TextColor(pal.subtle)
					}
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(c, item.ID).FontSize(11).Font(pal.mono).TextColor(t.TextMuted).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Selectable()
						if smallIconButton(c, pal, icCopy, tx("复制完整哈希")).Clicked() {
							s.copyCommitHash(gh, item)
						}
					})
					if len(item.ParentIDs) > 0 {
						ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx("父提交")).FontSize(11.5).TextColor(pal.subtle)
							for _, pid := range item.ParentIDs {
								pid := pid
								if smallButton(c, btnGhost, githistory.ShortHash(pid)).Clicked() {
									s.jumpToGitCommit(gh, pid)
								}
							}
						})
					}
				})

				// Changed files & unified diff section.
				ui.Row(c).Padding(8, 0, 0).Gap(8).AlignItems(ui.Center).
					BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
					ui.Text(c, tx("改动文件")).FontSize(12).FontWeight(600).TextColor(t.TextMuted).Grow(1)
					if gh.diffRes != nil {
						ui.Text(c, txn("%d 个文件 · 基线 %s", len(gh.diffRes.Files), gh.diffRes.BaseShort)).
							FontSize(11.5).TextColor(pal.subtle)
					}
				})

				switch {
				case gh.diffLoading:
					ui.Row(c).Padding(8, 0).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).Size(14, 14).TextColor(pal.running)
						ui.Text(c, tx("正在加载提交改动…")).FontSize(12).TextColor(t.TextMuted)
					})
				case gh.diffErr != "":
					ui.Text(c, tx("加载改动失败：")+gh.diffErr).FontSize(12).TextColor(t.Danger).Selectable()
				case gh.diffRes == nil || len(gh.diffRes.Files) == 0:
					ui.Text(c, tx("此次提交没有文件改动")).FontSize(12).TextColor(t.TextMuted)
				default:
					// File list summary.
					ui.Column(c).Gap(2).Children(func() {
						for _, f := range gh.diffRes.Files {
							f := f
							label := diffStatusLabels[f.Status]
							if label == "" {
								label = f.Status
							}
							path := f.Path
							if f.OldPath != "" {
								path = f.OldPath + " → " + f.Path
							}
							if listRow(c, pal, "cf:"+f.Path, path, false, func() {
								tag(c, pal, label)
								ui.Text(c, path).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								changeStat(c, pal, pal.content, f.Added, f.Removed)
							}) {
								gh.diffJump = f.Path
							}
						}
					})

					// Per-file unified diffs.
					for i, f := range gh.diffRes.Files {
						f := f
						col := ui.Column(c).Key("cd:" + f.Path).Gap(4)
						if gh.diffJump == f.Path {
							col.ScrollIntoView()
							gh.diffJump = ""
						}
						col.Children(func() {
							switch {
							case f.Binary:
								nameDiffFile(c, pal, f.Path)
								ui.Text(c, tx("二进制文件")).FontSize(12).TextColor(t.TextMuted)
							case f.TooBig:
								nameDiffFile(c, pal, f.Path)
								ui.Text(c, fmt.Sprintf(tx("改动超过显示上限（+%d −%d）"), f.Added, f.Removed)).
									FontSize(12).TextColor(t.TextMuted)
							case len(gh.diffLines[i]) == 0:
								nameDiffFile(c, pal, f.Path)
								ui.Text(c, strings.TrimSpace(f.Text)).FontSize(11.5).Font(pal.mono).TextColor(t.TextMuted).Selectable()
							default:
								s.drawDiff(c, pal, diffDraw{
									lines: gh.diffLines[i],
									path:  f.Path,
									dir:   gh.dir,
									key:   item.ID + ":" + f.Path,
									open:  gh.diffShown,
									fold:  diffFold,
								})
							}
						})
					}
				}
			})
		})
	})
}

func (s *Shell) gitHistoryConfirmStrip(c *ui.Context, pal *palette, gh *gitHistoryOverlayState) {
	t := c.Theme()
	p := gh.pending
	if p == nil {
		return
	}
	if c.Shortcut(0, ui.KeyEscape) {
		gh.pending = nil
		return
	}
	creating := p.kind == ghActionCreateBranch
	trimmed := strings.TrimSpace(p.branchName)
	validName := githistory.IsValidNewBranchName(trimmed)
	invalidName := trimmed != "" && !validName

	target := p.commit.ShortID
	if p.branchRef != nil {
		target = p.branchRef.Name
	}
	promptText := fmt.Sprintf(tx("确认%s %s？"), gitHistoryActionTitle(p.kind), target)
	if p.kind == ghActionCreateBranch {
		promptText = fmt.Sprintf(tx("在 %s 创建分支，保留当前检出位置"), target)
	}
	if p.kind == ghActionRevert {
		promptText = fmt.Sprintf(tx("创建新提交，撤销 %s 的改动？"), target)
	}
	if p.kind == ghActionCherryPick {
		promptText = fmt.Sprintf(tx("将 %s 的改动提交到当前位置？"), target)
	}
	if p.kind == ghActionCheckout {
		promptText = fmt.Sprintf(tx("确认检出提交 %s？（将进入分离头指针状态）"), target)
	}

	ui.Column(c).Padding(12, 16).Gap(8).Background(pal.waitFill).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		ui.Text(c, promptText).FontSize(12.5).FontWeight(600).TextColor(t.Text)
		ui.Text(c, gh.dir).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Tooltip(gh.dir)
		ui.Text(c, p.commit.Subject).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		if creating {
			var in ui.Element
			if invalidName {
				in = badTextField(c, pal, &p.branchName, btnS)
			} else {
				in = textField(c, pal, &p.branchName, btnS, true)
			}
			in.Placeholder(tx("输入新分支名，例如 feat/my-branch")).Label(tx("新分支名")).AutoFocus()
			if in.Submitted() && validName {
				s.runGitHistoryAction(gh)
				return
			}
			if invalidName {
				ui.Text(c, tx("分支名不合法，请换一个名称")).FontSize(11.5).TextColor(t.Danger)
			}
		}
		ui.Row(c).Gap(8).Children(func() {
			canRun := !gh.blocked() && (!creating || validName)
			if smallUsableButton(c, btnPrimary, fmt.Sprintf(tx("确认%s"), gitHistoryActionTitle(p.kind)), canRun).Clicked() {
				s.runGitHistoryAction(gh)
			}
			if smallButton(c, btnGhost, tx("取消")).Clicked() {
				gh.pending = nil
			}
		})
	})
}

// nameDiffFile names a file whose diff is not drawn.
func nameDiffFile(c *ui.Context, pal *palette, path string) {
	ui.Text(c, path).FontSize(12.5).FontWeight(600)
}
