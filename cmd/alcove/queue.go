package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

// alcove --queue prints what is queued and running on this computer, from
// the scheduling journal; it needs no running Alcove and changes nothing.
// --follow goes on with one line per change, --json writes JSON lines.
func queueWanted(args []string) bool { return slices.Contains(args[1:], "--queue") }

func runQueue(args []string) error {
	attachConsole()
	data, err := paths.DataDir()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return printQueue(ctx, os.Stdout, app.SchedulerLog(data), slices.Contains(args, "--follow"), slices.Contains(args, "--json"), 500*time.Millisecond)
}

// queueLine is one task, as --json writes it. Prompts stay out of it.
type queueLine struct {
	Seq       uint64    `json:"seq,omitempty"`
	Event     string    `json:"event,omitempty"`
	At        time.Time `json:"at,omitzero"`
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	State     string    `json:"state"`
	Position  int       `json:"position,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Bot       string    `json:"bot,omitempty"`
	Workspace string    `json:"workspace,omitempty"`
	Session   string    `json:"session,omitempty"`
	Attempt   int       `json:"attempt,omitempty"`
	Parked    bool      `json:"parked,omitempty"`
}

func lineOf(t sched.Task) queueLine {
	return queueLine{ID: t.ID, Kind: t.Kind, State: string(t.State), Bot: t.Bot, Workspace: t.Workspace, Session: t.Session, Attempt: len(t.Runs), Parked: !t.Parked.IsZero()}
}

var queueStates = map[string]string{"queued": "排队", "running": "在跑", "succeeded": "完成", "failed": "失败", "cancelled": "已取消", "human": "等你处理"}

func (l queueLine) String() string {
	state := queueStates[l.State]
	if l.Parked {
		state = "等你回答"
	}
	if l.Position > 0 {
		state = fmt.Sprintf("排队第 %d 位", l.Position)
		if l.Reason != "" {
			state += " · " + l.Reason
		}
	}
	out := state + "\t" + l.ID
	if l.Bot != "" {
		out += "\tBot " + l.Bot
	}
	if l.Workspace != "" {
		out += "\t工作区 " + l.Workspace
	}
	if !l.At.IsZero() {
		out = l.At.Local().Format("15:04:05") + "\t" + out
	}
	return out
}

func printQueue(ctx context.Context, w io.Writer, path string, follow, asJSON bool, every time.Duration) error {
	put := func(l queueLine) error {
		if asJSON {
			return json.NewEncoder(w).Encode(l)
		}
		_, err := fmt.Fprintln(w, l)
		return err
	}
	view, err := sched.View(path, sched.Options{})
	for errors.Is(err, os.ErrNotExist) && follow {
		select { // Alcove has not scheduled anything yet
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
		view, err = sched.View(path, sched.Options{})
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	empty := true
	if err == nil {
		defer view.Close()
		for _, t := range view.RunningTasks("") {
			if t.Want != nil {
				continue // among the queued below
			}
			empty = false
			if err := put(lineOf(t)); err != nil {
				return err
			}
		}
		for _, e := range view.Queue() {
			empty = false
			l := lineOf(e.Task)
			l.Position, l.Reason = e.Position, e.Reason
			if err := put(l); err != nil {
				return err
			}
		}
	}
	if empty && !asJSON {
		fmt.Fprintln(w, "没有排队或在跑的任务")
	}
	for follow {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
		events, err := view.Refresh()
		if err != nil {
			return err
		}
		for _, e := range events {
			if e.ID == "" || e.Op == "heartbeat" && e.State == sched.Running {
				continue
			}
			t, _ := view.Get(e.ID)
			l := lineOf(t)
			l.ID, l.Kind, l.State = e.ID, e.Kind, string(e.State)
			l.Seq, l.Event, l.At = e.Seq, e.Op, e.At
			l.Parked = l.Parked && e.State == sched.Running
			if err := put(l); err != nil {
				return err
			}
		}
	}
	return nil
}
