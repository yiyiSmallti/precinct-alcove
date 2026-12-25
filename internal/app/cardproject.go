package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Auto-project for personal cards: an unbound personal card gets a fresh
// folder under ScratchDir (or its topmost parent's) instead of making a new
// user pick a folder first. Only the card's home binds it, under lockCard,
// so concurrent executor starts of one card (or sibling cards of one root)
// share the project. Hands.Workspaces still gates which bots may have one:
// "ask" and "bound" allow workspaces (a new folder is bound once the card
// points at it), while "none", "" and "isolated" keep their existing rules.

// cardAutoProjectEligible reports whether c, a card of personal bot b, may
// receive a host-created folder on this device.
func (a *App) cardAutoProjectEligible(c board.Card, b bots.Bot) bool {
	if c.Project != nil || c.Room != "" || isOrgBot(c.Assignee) || isOrgBot(b.ID) || b.Source == bots.SourceOrg {
		return false
	}
	if c.Home != "" && c.Home != a.Identity.ID {
		return false
	}
	// FromPeer cards came from another device; a card pinned to another
	// device would run where this ScratchDir folder does not exist.
	if c.FromPeer || c.Pending || (c.Device != "" && c.Device != "auto" && c.Device != a.Identity.ID) {
		return false
	}
	if b.Home != "" && b.Home != a.Identity.ID {
		return false
	}
	if b.Hands.Workspaces != "ask" && b.Hands.Workspaces != "bound" {
		return false
	}
	return filepath.IsAbs(a.ScratchDir())
}

// cardMadeProject is the workspace a bot's task for a card starts in without
// asking the owner: the card's own, when Alcove made its folder for that card
// or its group; a card with none yet gets one now. "" in every other case, a folder of the owner's above all:
// those ask as before (confirmDispatch).
func (a *App) cardMadeProject(ctx context.Context, plugin string, r sidecar.TaskRequest, runtime string) string {
	if plugin != dailyBrain || r.Origin != "daily" || r.ReviewCard == "" || r.Bot == "" || r.Bot == bots.IndexID || isOrgBot(r.Bot) ||
		r.WorkspaceID != "" || r.CardID != "" || r.LayerFrom != "" || r.Branch != "" || r.Base == baseRemoteDefault ||
		(r.Device != "" && r.Device != a.Identity.ID) || strings.HasPrefix(r.ID, "from.") {
		return ""
	}
	c, err := a.homeCardGet(r.ReviewCard)
	if err != nil || c.Assignee != r.Bot || c.Home != a.Identity.ID || c.FromPeer || c.Pending || c.Project != nil || board.Terminal(c.State) {
		return ""
	}
	b, ok := a.localBot(r.Bot)
	if !ok || b.Home != a.Identity.ID || b.Source == bots.SourceOrg || a.cardProjectPolicyBlock(b) != "" ||
		(b.Hands.Workspaces != "ask" && b.Hands.Workspaces != "bound") ||
		(runtime != alrt.KindIndex && !slices.Contains(b.Hands.Executors, runtime)) {
		return ""
	}
	if c.WorkspaceID == "" {
		if c, err = a.ensureCardWorkspace(ctx, r.Bot, r.ReviewCard); err != nil || c.WorkspaceID == "" {
			return ""
		}
	}
	w, err := a.Workspaces.Find(c.WorkspaceID)
	if err != nil || !w.Made || w.OwnerName() != workspace.Personal || w.Isolation != nil || w.Missing() {
		return ""
	}
	return w.ID
}

func (a *App) cardProjectPolicyBlock(b bots.Bot) string {
	if a.ownBotsOff(b) {
		return disabledWhy
	}
	if !a.localEnabled() {
		return "组织策略关闭了本机执行（executors.local.enabled=false），不能新建项目"
	}
	return ""
}

// cardAncestorChain returns c followed by its local ancestors, topmost last.
func (a *App) cardAncestorChain(id string) []board.Card {
	c, err := a.homeCardGet(id)
	if err != nil {
		return nil
	}
	out := []board.Card{c}
	seen := map[string]bool{id: true}
	for cur := c; cur.ParentID != ""; {
		if seen[cur.ParentID] || len(out) > board.MaxDepth+16 {
			break
		}
		seen[cur.ParentID] = true
		p, err := a.homeCardGet(cur.ParentID)
		if err != nil {
			break
		}
		out = append(out, p)
		cur = p
	}
	return out
}

// ensureCardWorkspace is ensureCardWorkspaceLocked with the card lock taken.
func (a *App) ensureCardWorkspace(ctx context.Context, botID, cardID string) (board.Card, error) {
	unlock := a.lockCard(cardID)
	defer unlock()
	return a.ensureCardWorkspaceLocked(ctx, botID, cardID)
}

// ensureCardWorkspaceLocked binds cardID to a workspace when it can and may:
// an ancestor's workspace, or a new project made for the topmost ancestor.
// Callers hold lockCard(cardID) already. The card is returned as stored, so
// when it still has no WorkspaceID the caller applies its old refusal.
func (a *App) ensureCardWorkspaceLocked(ctx context.Context, botID, cardID string) (board.Card, error) {
	c, b, err := a.cardForHand(botID, cardID)
	if err != nil || c.WorkspaceID != "" {
		return c, err
	}
	if !a.cardAutoProjectEligible(c, b) {
		return c, nil
	}
	if why := a.cardProjectPolicyBlock(b); why != "" {
		return c, errCard("%s", why)
	}
	chain := a.cardAncestorChain(cardID)
	if len(chain) == 0 {
		return c, board.ErrNotFound
	}
	rootID := chain[len(chain)-1].ID
	if rootID != cardID {
		// Descendant -> root is the one lock order used here: nothing holding
		// a root's lock ever takes a descendant's card lock.
		unlock := a.lockCard(rootID)
		defer unlock()
	}
	// Re-read under the root lock: a sibling may have just built the root's
	// project, or bound it while this call waited.
	chain = a.cardAncestorChain(cardID)
	if len(chain) == 0 {
		return c, board.ErrNotFound
	}
	root := chain[len(chain)-1]
	// Reuse the nearest bound ancestor's workspace (the immediate parent
	// first) before making any folder.
	for _, p := range chain[1:] {
		if p.WorkspaceID != "" {
			return a.bindCardChainWorkspace(cardID, chain, p.WorkspaceID, nil)
		}
	}
	rb, err := a.handBot(root.Assignee)
	if err != nil || !a.cardAutoProjectEligible(root, rb) {
		return c, nil
	}
	if why := a.cardProjectPolicyBlock(rb); why != "" {
		return c, errCard("%s", why)
	}
	w, err := a.cardRootProject(ctx, root.ID, root.Title, root.PendingProjectDir)
	if err != nil {
		return c, err
	}
	return a.bindCardChainWorkspace(cardID, chain, w.ID, w)
}

// bindCardChainWorkspace points unbound cards of the chain at wsID and, when
// w is a project we just made, tells the card's bot's owner where work lives.
func (a *App) bindCardChainWorkspace(cardID string, chain []board.Card, wsID string, w *workspace.Workspace) (board.Card, error) {
	changed := false
	for _, p := range chain {
		if p.WorkspaceID != "" {
			continue
		}
		_, err := a.homeCardUpdate(p.ID, func(x *board.Card) error {
			if x.WorkspaceID == "" {
				x.WorkspaceID = wsID
				x.PendingProjectDir = ""
				changed = true
			}
			return nil
		})
		if err != nil {
			return board.Card{}, err
		}
	}
	if changed {
		a.boardChanged()
	}
	out, err := a.homeCardGet(cardID)
	if err != nil {
		return out, err
	}
	if w != nil {
		// A fixed id makes a retried announcement an upsert, never a second
		// bubble in the conversation.
		ref, _ := json.Marshal(map[string]string{"cardId": out.ID})
		m := bots.Message{ID: "card-project-" + out.ID + "-" + w.ID, From: "bot", Kind: "progress",
			Text: fmt.Sprintf("放在项目「%s」里", w.Name), Card: ref, TS: a.now()}
		if _, err := a.Chats.Upsert(a.Identity.ID, out.Assignee, m); err != nil {
			a.pluginLog("host", "warn", "telling the card's project: "+err.Error())
		} else {
			a.broadcastBotMessage(out.Assignee, m)
			a.botsChanged()
		}
	}
	return out, nil
}

// setCardPendingDir records the folder an interrupted creation is making,
// without clobbering a binding that already landed.
func (a *App) setCardPendingDir(rootID, dir string) (bool, error) {
	claimed := false
	_, err := a.homeCardUpdate(rootID, func(x *board.Card) error {
		if x.WorkspaceID == "" {
			x.PendingProjectDir = dir
			claimed = true
		}
		return nil
	})
	return claimed, err
}

func (a *App) clearCardPendingDir(rootID, dir string) {
	_, _ = a.homeCardUpdate(rootID, func(x *board.Card) error {
		if x.PendingProjectDir == dir {
			x.PendingProjectDir = ""
		}
		return nil
	})
}

// cardRootProject makes (or finishes making after a crash) rootID's project.
// PendingProjectDir on the root card is written before Mkdir, so a restart
// recognizes its own empty folder and never mistakes it for a user's folder.
func (a *App) cardRootProject(ctx context.Context, rootID, title, pending string) (*workspace.Workspace, error) {
	setPending := func(dir string) (bool, error) { return a.setCardPendingDir(rootID, dir) }
	clearPending := func(dir string) { a.clearCardPendingDir(rootID, dir) }
	bound := func() (string, error) {
		r, err := a.homeCardGet(rootID)
		if err != nil {
			return "", err
		}
		return r.WorkspaceID, nil
	}
	return a.ensureNamedProject(ctx, title, pending, setPending, clearPending, bound)
}

// ensureNamedProject makes a personal project folder under ScratchDir for
// title, or finishes one an interrupted call already started. Pending is
// persisted through setPending before Mkdir, so after a crash an empty folder
// recorded there is recognized as ours; any pre-existing folder, file or
// symlink at a candidate name is skipped for the next numbered name, never
// opened, reused or removed. setPending reports false when the owner (card or
// room) was bound meanwhile, and bound returns its workspace id.
func (a *App) ensureNamedProject(ctx context.Context, title, pending string, setPending func(string) (bool, error), clearPending func(string), bound func() (string, error)) (*workspace.Workspace, error) {
	parent := filepath.Clean(a.ScratchDir())
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	base := botProjectBaseName(title)
	// makeIn registers dir with the workspace store. A folder passed with
	// dirExists=false is made by atomic Mkdir here, so nothing pre-existing
	// is ever used or deleted on failure.
	made := func(w *workspace.Workspace) *workspace.Workspace {
		// Unmarked, its tasks ask the owner first, as in any other project.
		if err := a.Workspaces.SetMade(w.ID); err == nil {
			w.Made = true
		}
		return w
	}
	makeIn := func(name, dir string, dirExists bool) (*workspace.Workspace, error) {
		if !dirExists {
			if err := os.Mkdir(dir, 0o700); err != nil {
				return nil, err
			}
		}
		w, err := a.createWorkspace(ctx, name, dir, nil)
		if err != nil {
			// An existing workspace's folder is not ours to remove.
			if !errors.Is(err, workspace.ErrTaken) {
				a.dropBotProject(dir)
			}
			return nil, err
		}
		return made(w), nil
	}

	if pending != "" && filepath.Dir(pending) == parent {
		emptyDir := false
		if fi, lerr := os.Lstat(pending); lerr == nil && fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
			if entries, rerr := os.ReadDir(pending); rerr == nil && len(entries) == 0 {
				emptyDir = true
			}
		}
		foreign := false
		if w, err := a.Workspaces.ByDir(pending); err == nil && w != nil {
			if emptyDir && w.OwnerName() == workspace.Personal && w.Isolation == nil {
				// Workspaces.Create finished before the owner update did; the
				// card/group was never bound, so no executor wrote into the folder.
				return made(w), nil
			}
			if w.Missing() {
				// Only a dangling record of our interrupted folder remains.
				_ = a.Workspaces.Remove(w.ID)
			} else {
				foreign = true
			}
		}
		_, lerr := os.Lstat(pending)
		switch {
		case foreign:
			// Someone else's workspace or folder sits at the old name.
		case errors.Is(lerr, os.ErrNotExist):
			w, err := makeIn(filepath.Base(pending), pending, false)
			if err == nil {
				return w, nil
			}
			if !errors.Is(err, os.ErrExist) && !errors.Is(err, workspace.ErrTaken) {
				clearPending(pending)
				return nil, err
			}
			// The old folder path was taken meanwhile: pick a fresh suffix.
		case emptyDir:
			w, err := makeIn(filepath.Base(pending), pending, true)
			if err != nil {
				clearPending(pending)
				return nil, err
			}
			return w, nil
		}
		// A non-empty folder (or file/symlink) not made by us is left alone.
		clearPending(pending)
	}

	for n := 1; ; n++ {
		name := botProjectCandidate(base, n)
		dir := filepath.Join(parent, name)
		claimed, err := setPending(dir)
		if err != nil {
			return nil, err
		}
		if !claimed {
			if id, berr := bound(); berr == nil && id != "" {
				if w, ferr := a.Workspaces.Find(id); ferr == nil {
					return w, nil
				}
			}
			return nil, errors.New("项目在创建时已被绑定")
		}
		w, err := makeIn(name, dir, false)
		if errors.Is(err, os.ErrExist) || errors.Is(err, workspace.ErrTaken) {
			continue // occupied before our Mkdir: never touch it
		}
		if err != nil {
			clearPending(dir)
			return nil, err
		}
		return w, nil
	}
}

// changeCardWorkspace is the owner's 换项目 action. Only a personal card that
// has not started an executor can move; the host checks it under lockCard so
// an executor start and a switch cannot pass each other.
func (a *App) changeCardWorkspace(ctx context.Context, req mesh.CardUpdateRequest) (board.Card, error) {
	unlock := a.lockCard(req.ID)
	defer unlock()
	c, err := a.homeCardGet(req.ID)
	if err != nil {
		return board.Card{}, err
	}
	if c.Project != nil || isOrgBot(c.Assignee) || strings.HasPrefix(c.Assignee, orgKey) {
		return c, errCard("组织的卡片不能换项目")
	}
	if c.Room != "" {
		return c, errCard("群里的卡片一律用群的项目，请在群设置里更换项目")
	}
	if board.Terminal(c.State) {
		return c, errCard("卡片已经结束，不能换项目")
	}
	if c.Pending || (c.Home != "" && c.Home != a.Identity.ID) {
		return c, errCard("卡片不在本机，不能换项目")
	}
	if c.Hand != nil {
		if len(c.Hand.Executors) > 0 || c.Hand.State != "" {
			return c, errCard("这张卡片已有执行者在跑，先停下再换项目")
		}
	}
	if c.State == board.Running || c.State == board.Planning {
		return c, errCard("这张卡片已有执行者在跑或正在进行，先停下再换项目")
	}
	if req.WorkspaceID == "" {
		return c, errCard("请选择一个项目工作区")
	}
	w, err := a.Workspaces.Find(req.WorkspaceID)
	if err != nil || w == nil {
		return c, errCard("工作区不存在或已移除")
	}
	if w.OwnerName() != workspace.Personal {
		return c, errCard("个人卡片只能换到个人工作区")
	}
	if w.Missing() {
		return c, errCard("工作区文件夹已经不在了")
	}
	if b, berr := a.handBot(c.Assignee); berr == nil && b.Hands.Workspaces == bots.WorkspaceIsolated {
		return c, errCard("隔离任务不能使用卡片共享目录")
	}
	out, err := a.homeCardUpdate(req.ID, func(x *board.Card) error {
		x.WorkspaceID = w.ID
		x.Worktree = ""
		x.PendingProjectDir = ""
		return nil
	})
	if err != nil {
		return c, err
	}
	a.boardChanged()
	return out, nil
}
