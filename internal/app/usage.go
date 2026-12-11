package app

import (
	"sort"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Token usage, counted from what sessions recorded: every reply of a
// session carries its token count (events.Session.UsageLog, kept in the
// task's transcript snapshot), and a session saved before that history was
// kept contributes its latest reply's count on the day the task last moved.
// Nothing here invents a number: a reply that carried no usage is not
// counted, and there is no price anywhere in Alcove, so no cost is reported.

// UsageTotals is token counts all told, and how many replies they came from.
type UsageTotals struct {
	Input, Output, CacheRead, CacheWrite int
	Total, Replies                       int
}

func (t *UsageTotals) add(u events.Usage) {
	t.Input += u.Input
	t.Output += u.Output
	t.CacheRead += u.CacheRead
	t.CacheWrite += u.CacheWrite
	t.Total += u.Total()
	t.Replies++
}

// UsageDay is one day's tokens. Day is a local date, "2006-01-02".
type UsageDay struct {
	Day string
	UsageTotals
}

// UsageWorkspace is one workspace's tokens.
type UsageWorkspace struct {
	ID, Name string
	UsageTotals
}

// UsageReport counts every recorded reply by day and by workspace, with
// this month's and all-time totals. Days ascend, workspaces descend by
// total tokens. A report with no recorded reply is zero throughout.
type UsageReport struct {
	Days       []UsageDay
	Workspaces []UsageWorkspace
	Month      UsageTotals
	Total      UsageTotals
}

// UsageReport reads the workspaces' tasks and their transcripts.
func (a *App) UsageReport() UsageReport {
	var rep UsageReport
	if a == nil {
		return rep
	}
	month := time.Now().Local().Format("2006-01")
	days := map[string]*UsageDay{}
	byWS := map[string]*UsageWorkspace{}
	add := func(id, name string, at time.Time, u events.Usage) {
		if at.IsZero() {
			return
		}
		local := at.Local()
		d, ok := days[local.Format("2006-01-02")]
		if !ok {
			d = &UsageDay{Day: local.Format("2006-01-02")}
			days[d.Day] = d
		}
		d.add(u)
		w, ok := byWS[id]
		if !ok {
			w = &UsageWorkspace{ID: id, Name: name}
			byWS[id] = w
		}
		w.add(u)
		rep.Total.add(u)
		if local.Format("2006-01") == month {
			rep.Month.add(u)
		}
	}
	wss, err := a.Workspaces.All()
	if err != nil {
		return rep
	}
	for i := range wss {
		id, name := wss[i].ID, wss[i].Name
		if name == "" {
			name = id
		}
		metas, _ := a.Tasks.List(id)
		for _, meta := range metas {
			var snap events.Snapshot
			if err := a.Tasks.LoadTranscript(id, meta.ID, &snap); err != nil {
				continue
			}
			if len(snap.UsageLog) > 0 {
				for _, e := range snap.UsageLog {
					add(id, name, e.At, e.Usage)
				}
			} else if snap.Usage != nil && *snap.Usage != (events.Usage{}) {
				// Saved before reply history was kept: its latest
				// reply, on the day the task last moved.
				add(id, name, meta.UpdatedAt, *snap.Usage)
			}
		}
	}
	for _, d := range days {
		rep.Days = append(rep.Days, *d)
	}
	sort.Slice(rep.Days, func(i, j int) bool { return rep.Days[i].Day < rep.Days[j].Day })
	for _, w := range byWS {
		rep.Workspaces = append(rep.Workspaces, *w)
	}
	sort.Slice(rep.Workspaces, func(i, j int) bool {
		if rep.Workspaces[i].Total != rep.Workspaces[j].Total {
			return rep.Workspaces[i].Total > rep.Workspaces[j].Total
		}
		return rep.Workspaces[i].Name < rep.Workspaces[j].Name
	})
	return rep
}
