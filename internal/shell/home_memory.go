package shell

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type homeStart struct {
	ws, label, prompt, reason string
}

// A clue belongs to exactly one destination. Personal diary entries and
// unscoped memories belong to the default folder, never to a team project.
type homeClue struct {
	ws, project            string
	at                     time.Time
	prior, request, result string
	source                 string
}

type homeSuggestions struct {
	raw        json.RawMessage
	notes      []homeClue
	previous   []homeClue
	generation uint64
	day        int
	items      []homeStart
}

const dailyMemoryPage = "@precinct/daily#memory"

// Read only what the personal assistant has published to its memory page.
// Never open a plugin's store or use unsaved form edits. Changes, including
// forget-day and deletions, replace the whole contribution.
func (s *Shell) dailyClues() []homeClue {
	if s.isRemote() && !s.showsHost() || s.hostContribs[dailyMemoryPage] != s.showsHost() {
		return nil
	}
	h := &s.homeSuggestions
	raw := s.contribs[dailyMemoryPage].Raw
	if !bytes.Equal(raw, h.raw) {
		h.raw, h.notes = raw, nil
		var page settingsPage
		if json.Unmarshal(raw, &page) == nil {
			for _, section := range page.Sections {
				if clue, ok := memoryClue(section); ok {
					h.notes = append(h.notes, clue)
				}
			}
		}
	}
	return h.notes
}

// The daily page identifies diary days by forget-day:<date> and saved
// memories by text:<id>. Ignore unrelated controls and undated notes.
func memoryClue(section settingsSection) (homeClue, bool) {
	for _, f := range section.Fields {
		if date, ok := strings.CutPrefix(f.ID, "forget-day:"); ok && f.Type == "button" {
			at, err := time.ParseInLocation(time.DateOnly, date, time.Local)
			return homeClue{at: at, result: section.Description, source: "日记"}, err == nil
		}
		if f.Type != "textarea" || !strings.HasPrefix(f.ID, "text:") {
			continue
		}
		parts := strings.Split(section.Description, " · ")
		at, err := time.ParseInLocation("记于 2006-01-02 15:04", parts[0], time.Local)
		var text string
		if err != nil || json.Unmarshal(f.Value, &text) != nil {
			break
		}
		n := homeClue{at: at, result: text, source: "记忆"}
		for _, p := range parts[1:] {
			if id, ok := strings.CutPrefix(p, "只用于工作区 "); ok && id != "" {
				n.ws = id
			} else if strings.Contains(p, "工作区") {
				return homeClue{}, false
			}
		}
		return n, true
	}
	return homeClue{}, false
}

// Read the latest exchange, not the title or intermediate tool output.
// An earlier proposal is stale as soon as the user sends another message.
func conversationClue(t *taskView) homeClue {
	n := homeClue{at: t.meta.UpdatedAt, source: "对话"}
	es := t.session.Entries
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		switch e.Kind {
		case events.User:
			if e.WorkRound != 0 || e.From != "" || e.Streaming || strings.HasPrefix(e.Text, "/") {
				return homeClue{}
			}
			// Only the user can supply an example of a follow-up.
			for j := i - 1; j >= 0 && j >= i-128; j-- {
				if es[j].Kind == events.User {
					if es[j].WorkRound == 0 {
						n.prior = es[j].Text
					}
					break
				}
			}
			n.request = e.Text
			if app.IsPinIntroTitle(n.request) {
				_, n.request, _ = strings.Cut(n.request, "\n\n")
			}
			return n
		case events.Assistant:
			if e.Streaming {
				return homeClue{}
			}
			if n.result == "" {
				n.result = e.Text
			}
		}
	}
	return homeClue{}
}

func (s *Shell) suggestStarts(w workspace.Workspace, now time.Time) []homeStart {
	if !s.scope.includes(w) {
		return nil
	}
	cutoff := now.AddDate(0, 0, -14)
	var notes, clues []homeClue
	if w.OwnerName() == workspace.Personal {
		notes = s.dailyClues()
	}
	collect := func(project workspace.Workspace) {
		name := ""
		if project.ID != w.ID {
			name = project.Name
		}
		add := func(n homeClue) {
			if n.at.Before(cutoff) || n.at.After(now) {
				return
			}
			if len(n.result) > 8192 {
				// Avoid turning the second half of a quoted or negated
				// sentence into an instruction.
				_, n.result, _ = strings.Cut(n.result[len(n.result)-8192:], "\n")
			}
			n.ws, n.project = project.ID, name
			clues = append(clues, n)
		}
		for _, n := range notes {
			if n.ws == project.ID || n.ws == "" && project.ID == s.scratchID {
				add(n)
			}
		}
		v := s.views[project.ID]
		if v == nil && !s.isRemote() && s.App != nil && len(s.index[project.ID]) > 0 {
			// A narrow window may have started with the sidebar hidden.
			v = s.view(project.ID)
		}
		if v == nil {
			return
		}
		for _, meta := range s.index[project.ID] {
			t := v.tasks[meta.ID]
			if t == nil || t.session == nil || t.meta.UpdatedAt.Before(cutoff) || t.meta.Source != "" ||
				t.meta.HandedTo != "" || t.meta.HeldBy != "" || t.meta.GTD == tasks.GTDDone || t.meta.GTD == tasks.GTDLater {
				continue
			}
			row := s.sidebarSession(v, t)
			// A finished turn can still describe a gap. Never restart work
			// that is in progress, paused for approval or explicitly closed.
			if row.status.mark == markRun || row.status.mark == markWait || row.status.mark == markStop ||
				row.status.word == wordWaitRuntime || row.status.word == wordQueued ||
				s.settings.SidebarGTD && row.group() != groupDone && s.statusCollapsed(row.group()) {
				continue
			}
			if n := conversationClue(t); n.request != "" && n.result != "" {
				add(n)
			}
		}
	}
	collect(w)
	if w.ID != "" && w.ID == s.scratchID && w.OwnerName() == workspace.Personal {
		for _, project := range s.workspaces {
			if project.ID != w.ID && project.OwnerName() == workspace.Personal {
				collect(project)
			}
		}
	}
	// Immediate-mode UI: do not re-parse conversations every frame.
	h := &s.homeSuggestions
	if h.day == now.YearDay() && slices.Equal(h.previous, clues) {
		return h.items
	}
	h.day, h.previous, h.items = now.YearDay(), clues, nil
	h.generation++
	gen := h.generation
	size := 0
	for _, n := range clues {
		size += len(n.request) + len(n.result) + len(n.prior)
	}
	// Keep the first frame stable for short exchanges. Analyze longer
	// histories off the UI thread using only immutable string snapshots.
	if size <= 4096 && len(clues) <= 8 {
		h.items = inferStarts(now, slices.Clone(clues))
		return h.items
	}
	go func() {
		items := inferStarts(now, slices.Clone(clues))
		s.post(func() {
			if gen == h.generation {
				h.items = items
			}
		})
	}()
	return nil
}
