package shell

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/aivault"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func historyResumeArgs(program, id string) []string {
	return aivault.ResumeArgs(program, id)
}

// Resolve the directory shown in the preview, not whichever project happens
// to be selected when the disk lookup completes.
func (s *Shell) continueHistory(row aivault.Session, dir, view, dest string) {
	h := &s.history
	if h.busy || s.isRemote() || dir == "" {
		return
	}
	h.problem = ""
	var claims []nativeClaim
	if dest == "" {
		if s.openOwned(row, view) {
			return
		}
		claims = s.nativeClaims(row)
	}
	h.busy = true
	selected := h.selected
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		owner, err := s.nativeOwner(ctx, claims, row.ID)
		id := ""
		if err == nil && owner == nil {
			id, err = s.historyWorkspace(dir)
		}
		s.post(func() {
			h.busy = false
			if s.isRemote() || h.selected != selected || s.quitting.Load() {
				return
			}
			if err != nil {
				h.problem = describe(err)
				return
			}
			if owner != nil {
				s.takeNative(owner.v, owner.k, view)
				return
			}
			v := s.view(id)
			if !s.historyAllowed(v) {
				h.problem = tx("仅支持在本机个人项目中继续")
				return
			}
			if dest != "" {
				s.historyDraft(v, row, dest)
				return
			}
			s.resumeHistory(v, row, view)
		})
	}()
}

func (s *Shell) historyWorkspace(dir string) (string, error) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("原项目目录不可用，请检查文件夹")
	}
	w, err := s.App.Workspaces.ByDir(dir)
	if err != nil {
		return "", err
	}
	if w == nil {
		w, err = s.App.CreateWorkspace(context.Background(), "", dir)
		if err != nil {
			return "", err
		}
		s.reload()
	}
	if w.OwnerName() != workspace.Personal {
		return "", errors.New("无法将本机历史带入组织项目")
	}
	return w.ID, nil
}

func (s *Shell) historyDraft(v *wsView, row aivault.Session, dest string) {
	if !s.historyAllowed(v) || len(row.Messages) == 0 {
		return
	}
	if v.draft != "" || len(composerAttach[&v.draft]) != 0 || v.handing {
		s.history.problem = tx("目标项目已有草稿，请先处理后再交接")
		return
	}
	brief := agents.Handoff{Title: row.Title, From: termsess.Title(row.Agent), To: s.destTitle(dest), Dir: v.ws.Dir}
	for _, msg := range row.Messages {
		e := &events.Entry{Kind: events.Assistant, Text: msg.Text}
		if msg.User {
			e.Kind = events.User
		}
		brief.Entries = append(brief.Entries, e)
	}
	s.newTask(v.ws.ID)
	v.draftBot, v.draftRuntime = "", dest
	v.work = workOptions{}
	setDraft(&v.draft, brief.Brief())
	v.homeSide.hide()
	s.history.selected = nil
}

func (s *Shell) resumeHistory(v *wsView, row aivault.Session, view string) {
	if !s.historyAllowed(v) || !row.CanResume() {
		return
	}
	if !termsess.Rich(row.Agent) {
		view = viewTerminal
	}
	if s.openOwned(row, view) {
		return
	}
	term := &tasks.Terminal{Program: row.Agent, AgentSession: row.ID, RepoSession: uuid4(), View: view, Exited: true}
	if termsess.Rich(row.Agent) && !strings.HasSuffix(row.Path, ".zst") {
		term.Transcript = row.Path
	}
	id := "term-" + newID()[:16]
	tk := s.addTask(v, tasks.Task{ID: id, Title: row.Title, Runtime: tasks.RuntimeTerminal, Terminal: term})
	tk.term = &termState{dir: v.ws.Dir, rec: &termsess.Records{Dir: s.App.TerminalDir(id)}, patches: map[string]string{}, conv: termsess.NewConversation(row.Agent)}
	s.openTask(v, id)
	s.reloadTranscript(v, tk) // what was said shows also when the program does not start
	s.App.BroadcastTerminalStateChanged("terminal.created")
	s.launchTerminal(v, tk, true, false, "")
}
