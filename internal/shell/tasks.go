package shell

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Tasks (the sidebar's list): each is a runtime session of the workspace. The
// user's start as "chat-<id>"; a plugin's (the cloud bot's local tasks)
// are "task-<id>"; "main-<workspace>" is the one conversation a workspace
// had before tasks.

// taskSession reports whether a session id is one the sidebar lists.
func taskSession(id string) bool {
	return strings.HasPrefix(id, "chat-") || strings.HasPrefix(id, "task-") || strings.HasPrefix(id, "main-")
}

// sourceOf is who started a session: "" for the user, else the plugin that
// owns the workspace or that the user let run the task there.
func (s *Shell) sourceOf(w workspace.Workspace, id string) string {
	return s.App.SessionSource(w.ID, w.OwnerName(), id)
}

// sourceLabel names who started a task: the cloud bot for a workspace a
// plugin owns, else the plugin the user let run it.
func (s *Shell) sourceLabel(w workspace.Workspace, source string) string {
	if source == dailySource {
		return s.agentName()
	}
	if source == w.OwnerName() {
		return tx("云端 bot")
	}
	return s.pluginTitle(source)
}

// addIndexed adds the tasks read from the index that v does not show yet.
func (s *Shell) addIndexed(v *wsView) {
	for _, t := range s.index[v.ws.ID] {
		if v.tasks[t.ID] == nil {
			s.addTask(v, t)
		}
	}
}

// addTask adds a task view, with its transcript when one was saved.
func (s *Shell) addTask(v *wsView, meta tasks.Task) *taskView {
	now := time.Now().UTC()
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = now
	}
	if meta.UpdatedAt.IsZero() {
		meta.UpdatedAt = now
	}
	if meta.Terminal != nil {
		tc := *meta.Terminal
		meta.Terminal = &tc
	}
	saved := s.indexed(v.ws.ID, meta.ID)
	t := &taskView{meta: meta, session: events.NewSession(meta.ID), open: map[string]bool{}}
	var snap events.Snapshot
	if err := s.App.Tasks.LoadTranscript(v.ws.ID, meta.ID, &snap); err == nil {
		t.session.Restore(snap)
	} else {
		t.legacy = meta.ID == app.LegacySessionID(v.ws.ID)
	}
	s.restoreComposer(v.ws.ID, meta.ID, &t.input, &t.queued, &t.chat.saved)
	v.tasks[meta.ID] = t
	if t.retitle() && s.indexed(v.ws.ID, meta.ID) {
		// A title the old build made from the folder is taken again as the
		// task comes back, not on its next event: the list says what it is.
		s.saveTask(v, t)
	}
	if meta.Terminal != nil && saved && s.App != nil {
		s.attachTerminal(v, t)
		if !t.isACP() {
			t.term.attach = composerAttach[&t.input]
			delete(composerAttach, &t.input)
		}
	}
	if meta.HandedTo == "-" && saved {
		// Alcove quit while the task was being handed over: it is the
		// task's own again, in the store too (the host's handedError and
		// the phone read it there). One not yet indexed is saved below.
		t.meta.HandedTo = ""
		if s.App != nil && s.indexed(v.ws.ID, meta.ID) {
			s.saveTask(v, t)
		}
	}
	if meta.HeldBy != "" && saved && s.App != nil && !s.daemonHolds(v.ws.ID, meta.HeldBy) {
		// Read back after a restart: no terminal runs to hold it.
		s.dropStaleHold(v, t)
	}
	if !s.indexed(v.ws.ID, meta.ID) {
		s.index[v.ws.ID] = append(s.index[v.ws.ID], meta)
		s.saveTask(v, t)
	}
	return t
}

func (s *Shell) indexed(ws, id string) bool {
	for _, t := range s.index[ws] {
		if t.ID == id {
			return true
		}
	}
	return false
}

func (t *taskView) prependQueued(text string) {
	t.queued = append([]queuedMsg{{id: newID()[:8], text: text}}, t.queued...)
}

// startTurn marks a turn starting with a message on its way: from now its
// clocks count (turnBegan), before the runtime says it runs.
func (t *taskView) startTurn(now time.Time) {
	t.starting = true
	if !t.session.Running() {
		t.sentAt = now
	}
}

// turnBegan is when the turn on its way began, for its clocks: when the
// runtime said it runs, or, while it is still starting, when its message
// was sent. It is zero when neither is known.
func (t *taskView) turnBegan() time.Time {
	if t.turnAt.IsZero() && t.starting {
		return t.sentAt
	}
	return t.turnAt
}

// runtimeExited settles partial output without dispatching queued messages.
// It reports whether the transcript changed.
func (t *taskView) runtimeExited(why string) bool {
	// Clean idle eviction between rounds can resume on the next prompt.
	if t.run != nil && (why != "" || t.run.timer == nil) {
		t.endWork(tx("运行中断，已停止自动执行"))
	}
	t.runtimeID = ""
	changed := t.session.Exited()
	if t.session.Running() {
		t.session.Interrupt(why)
		changed = true
	}
	t.stepAt = nil
	t.turnAt, t.lastProgress = time.Time{}, time.Time{}
	t.stopping = false
	t.steering = nil
	if t.pendingImmediate != "" {
		t.prependQueued(t.pendingImmediate)
		t.pendingImmediate = ""
	}
	return changed
}

func (t *taskView) dropSteering(text string) {
	if len(t.steering) == 0 {
		return
	}
	for i, st := range t.steering {
		if st == text || strings.HasSuffix(text, st) {
			t.steering = append(t.steering[:i], t.steering[i+1:]...)
			return
		}
	}
}

func (t *taskView) clearSteeredEntries(prevEntries int) {
	if len(t.steering) == 0 || len(t.session.Entries) <= prevEntries {
		return
	}
	for _, en := range t.session.Entries[prevEntries:] {
		if en.Kind == events.User {
			t.dropSteering(en.Text)
		}
	}
}

// nextQueuedOnIdle finishes a running turn's queue/steer state and returns the
// next prompt to dispatch automatically (if any).
func (t *taskView) nextQueuedOnIdle() string {
	t.chat.resumeQueue = false
	wasStopping := t.stopping
	t.stopping = false
	t.steering = nil
	if t.pendingImmediate != "" {
		next := t.pendingImmediate
		t.pendingImmediate = ""
		return next
	}
	if !wasStopping && t.err == "" && endedShort(t.session) == nil && len(t.queued) > 0 {
		if t.chat.editing != "" || t.chat.deleting != "" {
			t.chat.resumeQueue = true
			return ""
		}
		next := t.queued[0].text
		t.queued = t.queued[1:]
		return next
	}
	return ""
}

// These adapters allocate seq and turn numbers in memory. After an idle
// restart or a change of route they resume the agent thread, but number
// new events from 1. Index and dsh keep their durable log's cursor.
func (t *taskView) applyRuntimeEvent(runtimeID string, e alrt.Event) bool {
	if runtimeID != "" {
		// Tool output arrives on a separate connection. A late delta
		// must not move the cursor back to a retired process.
		if e.Method == "session.live" && t.runtimeID != "" && t.runtimeID != runtimeID {
			return false
		}
		t.runtimeID = runtimeID
		switch t.meta.RuntimeKind() {
		case "codex", "codex-native", "claude-code", "claude-code-native", "pi":
			t.session.BindProcess(runtimeID)
		}
	}
	kind := t.meta.RuntimeKind()
	t.session.CodexStepOffset = kind == "codex" || kind == "codex-native"
	return t.session.Apply(e.Method, e.Params)
}

// apply folds a runtime event into a task, keeping the index's title and
// order and the transcript in step.
func (s *Shell) apply(v *wsView, t *taskView, runtimeID string, e alrt.Event) {
	wasRunning, finished := t.session.Running(), t.session.Finished
	prevEntries := len(t.session.Entries)
	applied := t.applyRuntimeEvent(runtimeID, e)
	t.clearSteeredEntries(prevEntries)
	if len(t.session.Entries) > prevEntries {
		t.observeWork(t.session.Entries[prevEntries:])
	}
	if t.session.Finished != finished {
		// A tool call ended and may have written files: the file tree
		// reads the workspace again. It may also have pushed a branch or
		// opened its pull request: the panel links the task to it.
		s.staleFiles(v.ws.Dir)
		s.prCommands(v, t)
	}
	if !applied {
		return
	}
	s.observeTurn(v, t, e, wasRunning, prevEntries)
	// document observes appended entries and tail text itself. A final
	// event can also replace an earlier live entry behind a tool call.
	if d := t.chat.search; d != nil && e.Method == "session.event" {
		d.dirty = true
	}
	now := s.nowT()
	if t.session.Running() {
		t.lastProgress = now
	}
	// Appending more text to an existing entry does not change which tools
	// are running. Avoid a full history scan and a timer per output delta.
	if len(t.session.Entries) != prevEntries || t.session.Finished != finished || wasRunning != t.session.Running() {
		s.trackSteps(t, now)
	}
	changed := t.retitle()
	var dispatchNext string
	if running := t.session.Running(); running != wasRunning {
		t.meta.UpdatedAt = time.Now().UTC()
		changed = true
		if running {
			// A turn started elsewhere while waiting for our next round.
			if t.run == nil || t.run.timer != nil {
				t.endWork("")
			}
			// A turn the user sent began when they sent it.
			t.cancelIdleCompact()
			t.turnAt = now
			if t.starting && !t.sentAt.IsZero() {
				t.turnAt = t.sentAt
			}
			t.sentAt = time.Time{}
		} else if !t.turnAt.IsZero() {
			// The turn that just ended: how long it took, for its line.
			if key := lastTurnKey(t.session.Entries); key != "" {
				if t.turnTook == nil {
					t.turnTook = map[string]time.Duration{}
				}
				t.turnTook[key] = now.Sub(t.turnAt)
			}
			t.turnAt, t.lastProgress = time.Time{}, time.Time{}
			// A turn that ended out of the user's sight is news: its row in
			// the sidebar says how it ended until the task is opened.
			if s.page != pageWS+v.ws.ID || v.current != t.meta.ID {
				t.meta.Unread = true
			}
			s.noteTurnEnded(v, t)
			s.staleFiles(v.ws.Dir)
			if s.chatTools.files.root == taskDir(v, t) {
				s.chatTools.files.loaded = time.Time{}
			}
			s.saveTranscript(v, t)
			s.workIdle(v, t)
			s.quotaStopped(v, t)
			s.turnEnded(t)
			s.archiveTaskOutputs(v, t)
			dispatchNext = t.nextQueuedOnIdle()
			if dispatchNext == "" {
				s.armIdleCompact(v, t)
			}
			t.chat.compacting = false
			if dispatchNext == "" {
				s.askAfterTurn(v, t)
			}
		}
	}
	if changed {
		s.saveTask(v, t)
	}
	if dispatchNext != "" {
		// s.apply always handles a local runtime event (even under withLocalState
		// while mirroring a remote device), so dispatch must stay local.
		s.sendLocalWithMode(v, t, dispatchNext, "", true, nil)
	}
}

// noteStop keeps what was on its way when the user stopped a turn, by the
// turn: a call the model was still writing is dropped as never made when
// the turn ends, and the stop's row still says what it cut short.
func (s *Shell) noteStop(v *wsView, t *taskView) {
	es := t.session.Entries
	for i := len(es) - 1; i >= 0 && es[i].Kind != events.User; i-- {
		e := es[i]
		if e.Kind != events.Tool || e.Agent != "" || !e.Busy() {
			continue
		}
		what := ""
		if e.Streaming {
			what = oneLine(partialStrings(e.Args)["description"])
		} else {
			what, _ = s.stepLabel(v, t, e)
		}
		if what != "" {
			if t.stopWhat == nil {
				t.stopWhat = map[string]string{}
			}
			t.stopWhat[lastTurnKey(es)] = what
		}
		return
	}
}

// trackSteps keeps the start time of running tools for the background tab.
// A call the turn ended without (a stop cut it short, and its result never
// came) is not at work any more: its clock stops with the turn, so its row,
// 看板's preview and every other place read the one time it ran.
//
// Thinking is timed the same way: it goes on while it is the last thing the
// turn wrote, and the thinking a turn opens with began when the turn did,
// so its 思考 N 秒 goes on from the seconds the row counted before it came.
func (s *Shell) trackSteps(t *taskView, now time.Time) {
	busy := map[string]time.Time{}
	started := false
	running := t.session.Running()
	es := t.session.Entries
	for i, en := range es {
		at, ok := t.stepAt[en.Key]
		switch {
		case en.Busy() && (running || en.Done):
			if !ok {
				at, started = now, true
			}
			busy[en.Key] = at
		case en.Kind == events.Reasoning && en.Streaming && running && i == len(es)-1:
			if !ok {
				at = now
				if began := t.turnBegan(); !began.IsZero() && (i == 0 || es[i-1].Kind == events.User) {
					at = began
				}
			}
			busy[en.Key] = at
		case ok:
			// A call that ended since: how long it took, for its row.
			if t.stepTook == nil {
				t.stepTook = map[string]time.Duration{}
			}
			t.stepTook[en.Key] = now.Sub(at)
		}
	}
	t.stepAt = busy
	if started {
		time.AfterFunc(bgMinAge+100*time.Millisecond, func() { s.post(func() {}) })
	}
}

// Creation, title and timestamp changes share a versioned snapshot. Separate
// Put/Rename/Touch goroutines can otherwise rename before creation or let an
// older Put overwrite a title/worktree saved by a later event.
func (s *Shell) saveTask(v *wsView, t *taskView) {
	ws, meta := v.ws.ID, t.meta
	if meta.Terminal != nil {
		// The view goes on changing its own; the index and the save
		// get a copy.
		tc := *meta.Terminal
		meta.Terminal = &tc
	}
	for i := range s.index[ws] {
		if s.index[ws][i].ID == meta.ID {
			s.index[ws][i] = meta
			break
		}
	}
	gen := s.saves.next()
	key := ws + "\x00" + meta.ID + "\x00meta"
	write := func() {
		before, _ := s.App.Tasks.Get(ws, meta.ID)
		if err := s.App.Tasks.Put(ws, meta); err != nil {
			s.post(func() { t.err = tx("无法保存任务：") + describe(err) })
			return
		}
		// A phone shows the task's mode: tell it when the window, or a
		// plan approved in plan mode, changed it.
		if before.Permission != meta.Permission {
			s.App.TasksChanged("task.permission")
		}
	}
	t.flush = func() { s.saves.write(key, gen, write) }
	s.saves.background(key, gen, write)
}

// saveTaskField writes one field of a task in order with saveTask's
// snapshots: the writes before it go first, so an older snapshot cannot put
// the old value back, and one taken since, which has the field, drops it.
func (s *Shell) saveTaskField(v *wsView, t *taskView, set func(ws, id string)) {
	ws, id := v.ws.ID, t.meta.ID
	gen, before := s.saves.next(), t.flush
	flush := func() {
		if before != nil {
			before()
		}
		s.saves.write(ws+"\x00"+id+"\x00meta", gen, func() { set(ws, id) })
	}
	t.flush = flush
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		flush()
	}()
}

// saveTranscript writes what the task shows, for after a restart. Writes
// run in the background, one at a time, and a snapshot older than one
// already written is dropped, so the file never goes back in time.
func (s *Shell) saveTranscript(v *wsView, t *taskView) {
	var snap any = t.session.Snapshot()
	if s.App != nil {
		snap = s.App.RedactForStorage(snap)
	}
	ws, id := v.ws.ID, t.meta.ID
	gen := s.saves.next()
	s.saves.background(ws+"\x00"+id, gen, func() { s.App.Tasks.SaveTranscript(ws, id, snap) })
}

// transcriptSaves orders task metadata and transcript writes by snapshot.
type transcriptSaves struct {
	gen      uint64 // the last snapshot taken (UI thread)
	mu       sync.Mutex
	removing map[string]chan struct{}
	written  map[string]uint64 // the newest snapshot written, by task
	// pending counts writes still running, so tests can wait for them
	// before their data directory goes.
	pending sync.WaitGroup
}

func (ts *transcriptSaves) next() uint64 {
	ts.gen++
	return ts.gen
}

// background runs write off the UI thread, counted in pending.
func (ts *transcriptSaves) background(key string, gen uint64, save func()) {
	ts.pending.Add(1)
	go func() {
		defer ts.pending.Done()
		ts.write(key, gen, save)
	}()
}

func (ts *transcriptSaves) write(key string, gen uint64, save func()) {
	ts.lockAvailable([]string{key})
	defer ts.mu.Unlock()
	if ts.written == nil {
		ts.written = map[string]uint64{}
	}
	if gen <= ts.written[key] {
		return
	}
	save()
	ts.written[key] = gen
}

// remove runs a deletion in the same order as the writes and leaves a
// tombstone on each key, so a save queued before it cannot recreate the task.
func (ts *transcriptSaves) remove(keys []string, gen uint64, del func() error) error {
	ts.lockAvailable(keys)
	if ts.removing == nil {
		ts.removing = map[string]chan struct{}{}
	}
	done := make(chan struct{})
	for _, key := range keys {
		ts.removing[key] = done
	}
	ts.mu.Unlock()
	err := del()
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, key := range keys {
		delete(ts.removing, key)
	}
	close(done)
	if ts.written == nil {
		ts.written = map[string]uint64{}
	}
	if err == nil {
		for _, key := range keys {
			ts.written[key] = max(ts.written[key], gen)
		}
	}
	return err
}

// lastTurnKey is the key of the message that started the turn now over:
// the last one the user sent.
func lastTurnKey(es []*events.Entry) string {
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Kind == events.User {
			return es[i].Key
		}
	}
	return ""
}

// titleFrom makes a task title from what the user first asked: its first
// clause, short enough for the bar over the task and a sidebar row to say
// whole. The message itself keeps every word in its bubble.
func titleFrom(text string) string {
	line := titleLine(text)
	if utf8.RuneCountInString(line) > titleRunes {
		r := []rune(line)
		line = strings.TrimSpace(string(r[:titleRunes])) + "…"
	}
	return line
}

// titleLine is the clause a title is made of, whole, before titleRunes cuts
// it for the sidebar's row.
func titleLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = namedPart(strings.TrimSpace(line))
	if i := strings.IndexAny(line, "。！？!?;；"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	// The first clause names the work when it says enough on its own; the
	// rest (where to put it, what to do next) is in the message.
	if i := strings.IndexAny(line, "，,"); i >= 0 && utf8.RuneCountInString(line[:i]) >= titleClause {
		line = strings.TrimSpace(line[:i])
	}
	return line
}

// headTitle is a task's name as its header says it: a name cut to
// titleRunes from the first message reads whole there, so the bar's width
// cuts it, and only once it has no more room.
func headTitle(t *taskView) string {
	title := taskTitle(t)
	cut, ok := strings.CutSuffix(title, "…")
	if !ok {
		return title
	}
	// The first message, or the one on its way while the transcript has
	// none yet.
	first := t.sending
	for _, en := range t.session.Entries {
		if en.Kind == events.User {
			first = en.Text
			break
		}
	}
	if line := titleLine(promptText(first)); first != "" && strings.HasPrefix(line, cut) {
		return line
	}
	return title
}

// promptText is a user message without the pins a workspace put before it.
func promptText(txt string) string {
	if app.IsPinIntroTitle(txt) {
		if idx := strings.Index(txt, "\n\n"); idx >= 0 {
			return txt[idx+2:]
		}
	}
	return txt
}

// titleClause is how many characters a first clause needs to stand as the
// title; titleRunes is the longest a title gets before it is cut.
const (
	titleClause = 6
	titleRunes  = 24
)

// refersTo are the words that only say how something is to be used, as 按
// does in 按 queue-grid-snap.md 做: with the thing they point at gone, they
// point at nothing.
var refersTo = map[string]bool{
	"按": true, "按照": true, "照": true, "照着": true, "根据": true, "依据": true,
	"参考": true, "看": true, "看看": true, "看下": true, "读": true, "读下": true,
	"打开": true, "用": true, "从": true, "在": true,
}

// pointsAt reports whether a word only points at something rather than
// saying what to do: a path, a home path, a link, a command.
func pointsAt(word string) bool {
	switch {
	case strings.Contains(word, "://"), strings.Contains(word, "www."):
		return true
	case strings.HasPrefix(word, "/"), strings.HasPrefix(word, "~"):
		return true
	case strings.HasPrefix(word, "./"), strings.HasPrefix(word, "../"):
		return true
	case strings.HasPrefix(word, "$"), strings.HasPrefix(word, "`"):
		return true
	}
	return false
}

// afterVerb is a word without the verb it opens with: 做：把 is the word 把,
// the 做： only said how the thing before it is to be used.
func afterVerb(word string) string {
	for _, sep := range []string{"：", ":"} {
		if head, rest, ok := strings.Cut(word, sep); ok && refersTo[head] {
			return rest
		}
	}
	return word
}

// namedPart is the line without the words that only point at a file, a page
// or a command, and without the verbs that were there to read them: a title
// made of 「按 /Volumes/…/queue-grid-snap.md 做」 names no work.
func namedPart(line string) string {
	words := strings.Fields(line)
	if len(words) == 0 {
		return line
	}
	drop := make([]bool, len(words))
	for i, word := range words {
		if !pointsAt(word) {
			continue
		}
		drop[i] = true
		if i > 0 && refersTo[words[i-1]] {
			drop[i-1] = true
		}
		if i+1 < len(words) {
			words[i+1] = afterVerb(words[i+1])
		}
	}
	kept := make([]string, 0, len(words))
	for i, word := range words {
		if drop[i] {
			continue
		}
		if i > 0 && drop[i-1] {
			word = strings.TrimLeft(word, "：:，,、 ")
		}
		if word != "" {
			kept = append(kept, word)
		}
	}
	if len(kept) == 0 {
		// Nothing but what it points at: the thing it points at names it,
		// by its last part (/a/b/report.md is 报告 or report.md).
		if i, word := lastPointed(words); i >= 0 {
			return baseName(word)
		}
		return line
	}
	return strings.Join(kept, " ")
}

// lastPointed is the word the line ends up pointing at, if any.
func lastPointed(words []string) (int, string) {
	for i := len(words) - 1; i >= 0; i-- {
		if pointsAt(words[i]) {
			return i, words[i]
		}
	}
	return -1, ""
}

// baseName is the last part of a path or a link: the name of the thing.
func baseName(word string) string {
	word = strings.TrimRight(word, "/")
	if i := strings.IndexAny(word, "?#"); i >= 0 {
		word = word[:i]
	}
	if i := strings.LastIndexAny(word, "/\\"); i >= 0 && i+1 < len(word) {
		word = word[i+1:]
	}
	return word
}

// retitle names a task for the first thing the user asked it to do, in a few
// words, and reports whether it took a name: a runtime's own title only
// stands when there is no such message (a plugin's task), its placeholder is
// no name at all, and a title the old build made from the folder is no name
// at all either, so it is taken from the first message again.
func (t *taskView) retitle() bool {
	if strings.HasPrefix(strings.TrimSpace(t.meta.Title), "新任务，在") {
		t.meta.Title = ""
	}
	if t.meta.Title != "" {
		return false
	}
	title := ""
	for _, en := range t.session.Entries {
		if en.Kind == events.User {
			title = titleFrom(promptText(en.Text))
			break
		}
	}
	if title == "" {
		title = t.session.Title
		if app.IsPinIntroTitle(title) || strings.HasPrefix(strings.TrimSpace(title), "新任务") {
			title = ""
		}
	}
	if title == "" || title == t.meta.Title {
		return false
	}
	t.meta.Title = title
	return true
}

// taskTitle is what the list and header call a task.
func taskTitle(t *taskView) string {
	switch {
	case t.meta.Title != "":
		return t.meta.Title
	case t.legacy:
		return tx("之前的对话")
	case t.meta.Source != "":
		return tx("云端任务")
	}
	return tx("新任务")
}

// ordered lists a workspace's tasks for the sidebar: pinned first, then the
// newest made. It does not follow what a task last did, so a task that takes
// a turn stays where it was and the row under the pointer is the task the
// pointer meant (the board sorts by activity instead).
func ordered(v *wsView) []*taskView {
	out := make([]*taskView, 0, len(v.tasks))
	for _, t := range v.tasks {
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].meta, out[j].meta
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	return out
}

// owner finds the task a session belongs to: a task's own session, or the
// task that started the subagent whose session it is, with that subagent's
// call. ok is false for a session the window knows of no task for.
func (v *wsView) owner(sid string) (tk *taskView, agent *events.Entry, ok bool) {
	if sid == "" {
		return nil, nil, false
	}
	if t := v.tasks[sid]; t != nil {
		return t, nil, true
	}
	for _, t := range v.tasks {
		for _, e := range t.session.Entries {
			if e.Agent == sid {
				return t, e, true
			}
		}
	}
	return nil, nil, false
}

// owns reports whether a session is a task's own, or one of its subagents'.
func (v *wsView) owns(t *taskView, sid string) bool {
	if t == nil {
		return false
	}
	if sid == t.meta.ID {
		return true
	}
	tk, _, ok := v.owner(sid)
	return ok && tk == t
}

// asks reports whether a session waits on the user: its own approval or
// question.
func (v *wsView) asks(sid string) bool {
	for _, a := range v.approvals {
		if !a.answered && a.req.SessionID == sid {
			return true
		}
	}
	for _, q := range v.questions {
		if !q.answered && q.req.SessionID == sid {
			return true
		}
	}
	return false
}

// pending lists what a task waits on the user for: its own requests, and
// those of the subagents it started. A request from a session the window
// knows of no task for goes with the task shown (or the new-task page).
func (v *wsView) pending(t *taskView) (as []*approval, qs []*question) {
	mine := func(sid string) bool {
		if _, _, ok := v.owner(sid); ok {
			return v.owns(t, sid)
		}
		if !v.desk.acceptsUnowned(v.current) {
			return false
		}
		return t == nil && v.current == "" || t != nil && v.current == t.meta.ID
	}
	for _, a := range v.approvals {
		if !a.answered && mine(a.req.SessionID) {
			as = append(as, a)
		}
	}
	for _, q := range v.questions {
		if !q.answered && mine(q.req.SessionID) {
			qs = append(qs, q)
		}
	}
	return as, qs
}

// waiting reports whether a task waits on the user: its own approval or
// question, one of its subagents', or a step it needs a terminal for.
func (v *wsView) waiting(t *taskView) bool {
	if t.vaultAsk != nil {
		return true
	}
	if t.term != nil && (t.term.needsTerminal || t.term.acp != nil && len(t.term.acp.asks) > 0) {
		return true
	}
	for _, a := range v.approvals {
		if !a.answered && v.owns(t, a.req.SessionID) {
			return true
		}
	}
	for _, q := range v.questions {
		if !q.answered && v.owns(t, q.req.SessionID) {
			return true
		}
	}
	return false
}

// newTask shows the new-task page of workspace id.
func (s *Shell) newTask(id string) {
	if v := s.view(id); v != nil {
		v.current = ""
		s.deskNavigate(v, "")
		s.focus(id)
		refocusInput = &v.draft
	}
}

// focus shows workspace id's page and makes it where new tasks go; a
// project becomes the one the sidebar's switcher shows.
func (s *Shell) focus(id string) {
	s.page, s.curWS = pageWS+id, id
	if id != s.scratchID {
		s.curProj = id
	}
}

// openTask shows one task.
func (s *Shell) openTask(v *wsView, id string) {
	if !s.isRemote() && s.space.cleaning[tasks.Ref{Workspace: v.ws.ID, ID: id}] {
		s.notice = tx("正在清理该副本")
		return
	}
	s.visitSpaceTask(v, id)
	was := s.browsing(v)
	v.current = id
	s.deskNavigate(v, id)
	s.focus(v.ws.ID)
	s.sideChanged(v, was)
	if tk := v.tasks[id]; tk != nil {
		focusInput = &tk.input
		if tk.meta.Unread {
			s.setTaskUnread(v, tk, false)
		}
	}
	if s.isRemote() {
		s.fetchRemoteTranscript(v.ws.ID, id)
	}
}

func (s *Shell) renameTask(v *wsView, tk *taskView, title string) {
	title = strings.TrimSpace(title)
	if v == nil || tk == nil || title == "" {
		return
	}
	tk.meta.Title = title
	s.syncIndexMeta(v.ws.ID, tk.meta)
	if s.App != nil {
		s.saveTaskField(v, tk, func(ws, id string) { _ = s.App.Tasks.Rename(ws, id, title) })
	}
}

func (s *Shell) setTaskPinned(v *wsView, tk *taskView, pinned bool) {
	if v == nil || tk == nil {
		return
	}
	tk.meta.Pinned = pinned
	s.syncIndexMeta(v.ws.ID, tk.meta)
	if s.App != nil {
		s.saveTaskField(v, tk, func(ws, id string) { _ = s.App.Tasks.SetPinned(ws, id, pinned) })
	}
}

func (s *Shell) setTaskUnread(v *wsView, tk *taskView, unread bool) {
	if v == nil || tk == nil {
		return
	}
	tk.meta.Unread = unread
	s.syncIndexMeta(v.ws.ID, tk.meta)
	if s.App != nil {
		s.saveTaskField(v, tk, func(ws, id string) {
			if s.App.Tasks.SetUnread(ws, id, unread) == nil {
				s.App.ActivityChanged(false)
			}
		})
	}
}

func (s *Shell) syncIndexMeta(wsID string, meta tasks.Task) {
	list := s.index[wsID]
	for i := range list {
		if list[i].ID == meta.ID {
			list[i].Title = meta.Title
			list[i].GTD = meta.GTD
			list[i].Pinned = meta.Pinned
			list[i].Unread = meta.Unread
			return
		}
	}
}

func (s *Shell) copyText(text string) {
	if text == "" {
		return
	}
	if s.CopyText != nil {
		s.CopyText(text)
		return
	}
	mygo.Clipboard.WriteText(text)
}

// send starts the workspace's runtime if needed and sends the message on
// task t; a nil t starts a new task.
func (s *Shell) send(v *wsView, t *taskView, text string) {
	s.sendWithMode(v, t, text, "")
}

// queueMessage queues text to run after task t's current turn finishes, or
// sends it right away if t is already idle.
func (s *Shell) queueMessage(v *wsView, t *taskView, text string) {
	if t == nil || (!t.session.Running() && !t.starting) {
		s.sendWithMode(v, t, text, "")
		return
	}
	if t.meta.HeldBy != "" {
		t.err = tx("这个任务正在终端里人工接手，期间不接收输入。")
		setDraft(&t.input, text)
		return
	}
	t.err = ""
	t.queued = append(t.queued, queuedMsg{id: newID()[:8], text: text})
}

// sendImmediately injects text into a running task immediately: Index uses
// mid-turn steer so ongoing work continues; other runtimes stop the current
// turn and dispatch text as soon as the session becomes idle.
func (s *Shell) sendImmediately(v *wsView, t *taskView, text string) {
	s.sendImmediatelyOpts(v, t, text, false)
}

func (s *Shell) sendImmediatelyOpts(v *wsView, t *taskView, text string, restoreOnErr bool) {
	if t == nil || (!t.session.Running() && !t.starting) {
		s.sendWithModeOpts(v, t, text, "", restoreOnErr)
		return
	}
	if t.meta.HeldBy != "" {
		t.err = tx("这个任务正在终端里人工接手，期间不接收输入。")
		if restoreOnErr {
			t.prependQueued(text)
		} else {
			setDraft(&t.input, text)
		}
		return
	}
	if t.starting && !t.session.Running() {
		// Task initialization (worktree creation / runtime launch) is still in
		// flight; defer until the runtime is established.
		t.prependQueued(text)
		return
	}
	if t.meta.RuntimeKind() == alrt.KindIndex {
		t.err = ""
		t.steering = append(t.steering, text)
		// Always restore to the actionable queue if steer fails before the
		// runtime accepts it, since the composer has already been cleared.
		s.sendWithModeOpts(v, t, text, "steer", true)
		return
	}
	if s.isRemote() && s.remote.activeClient == nil {
		s.notice = tx("远程连接已断开")
		t.prependQueued(text)
		return
	}
	if t.pendingImmediate != "" {
		t.prependQueued(t.pendingImmediate)
	}
	if !t.stopping {
		s.stop(v, t)
	}
	t.pendingImmediate = text
}

// promoteQueued removes a queued message and sends it immediately (or sends it
// directly when the task is idle).
func (s *Shell) promoteQueued(v *wsView, t *taskView, id string) {
	for i, q := range t.queued {
		if q.id == id {
			t.queued = append(t.queued[:i], t.queued[i+1:]...)
			s.sendImmediatelyOpts(v, t, q.text, true)
			return
		}
	}
}

// removeQueued cancels a queued message before it is sent.
func (s *Shell) removeQueued(t *taskView, id string) {
	for i, q := range t.queued {
		if q.id == id {
			t.queued = append(t.queued[:i], t.queued[i+1:]...)
			return
		}
	}
}

func (s *Shell) sendWithMode(v *wsView, t *taskView, text, mode string) {
	s.sendWithModeOpts(v, t, text, mode, false)
}

func (s *Shell) sendWithModeOpts(v *wsView, t *taskView, text, mode string, restoreOnErr bool) {
	// A terminal destination picked for a new task opens on the resident
	// host the window shows (ADR 0017 第 2 期).
	if s.isRemote() && t == nil && strings.HasPrefix(v.draftRuntime, draftTerminal) {
		v.err = ""
		s.newTerminal(v, strings.TrimPrefix(v.draftRuntime, draftTerminal), false, text)
		return
	}
	if s.isRemote() {
		s.remoteSend(v, t, text, mode, restoreOnErr)
		return
	}
	s.sendLocalWithMode(v, t, text, mode, restoreOnErr, nil)
}

func (s *Shell) sendLocalWithMode(v *wsView, t *taskView, text, mode string, restoreOnErr bool, run *workRun) {
	if t != nil && s.space.cleaning[spaceRef(v, t)] {
		t.err = tx("正在清理该副本")
		if mode == "steer" {
			t.dropSteering(text)
		}
		if restoreOnErr {
			t.prependQueued(text)
		} else if text != "" { // not a scheduled round
			setDraft(&t.input, joinDraft(t.input, text))
		}
		return
	}
	if t != nil && t.copyCancel != nil {
		t.prependQueued(text)
		return
	}
	if t != nil {
		t.cancelIdleCompact()
		if text != "/compact" {
			t.chat.compacting = false
		}
		t.endWork("")
	}
	restore := func() {
		if restoreOnErr && t != nil {
			t.prependQueued(text)
		}
	}
	if s.chatRestoring(v, t) {
		s.holdForRewind(v, t, text, mode, restoreOnErr)
		return
	}
	if s.startErr != "" {
		msg := tx("Alcove 没有正常启动，暂时不能执行任务：") + s.startErr
		if t == nil {
			v.err = msg
		} else {
			t.err = msg
			if mode == "steer" {
				t.dropSteering(text)
			}
			restore()
		}
		return
	}
	if t == nil && strings.HasPrefix(v.draftRuntime, draftTerminal) {
		v.err = ""
		s.newTerminal(v, strings.TrimPrefix(v.draftRuntime, draftTerminal), s.newTaskWorktree(v), text)
		return
	}
	if t != nil && t.isTerminal() {
		s.terminalSend(v, t, text)
		return
	}
	if t != nil && t.meta.HandedTo != "" {
		t.err = tx("这个任务已经切换给别的 Agent，不再接收输入。")
		if mode == "steer" {
			t.dropSteering(text)
		}
		if restoreOnErr {
			restore()
		} else {
			setDraft(&t.input, text)
		}
		return
	}
	if t != nil && t.meta.HeldBy != "" {
		t.err = tx("这个任务正在终端里人工接手，期间不接收输入。")
		if mode == "steer" {
			t.dropSteering(text)
		}
		if restoreOnErr {
			restore()
		} else {
			setDraft(&t.input, text)
		}
		return
	}
	if t == nil {
		v.err = ""
		rtKind := s.settings.ProjectRuntime(v.ws.ID)
		if v.draftRuntime != "" {
			rtKind = alrt.NormalizeKind(v.draftRuntime)
		}
		if !s.isRuntimeReady(rtKind) {
			v.err = s.runtimeTitle(rtKind) + tx(" 运行时未安装或未就绪，请安装该运行时或显式选择其它运行时。")
			return
		}
		perm := s.taskPermission(v, nil)
		if perm == permission.Workspace {
			perm = ""
		}
		meta := tasks.Task{ID: "chat-" + newID()[:16], Title: titleFrom(text), Runtime: rtKind, Permission: perm}
		if s.newTaskWorktree(v) {
			meta.PendingWorktree = s.pendingCopy(v, text)
		}
		t = s.addTask(v, meta)
		t.work.beforePlan = v.work.beforePlan
		v.draftPermission = ""
		v.work = workOptions{}
		v.current = t.meta.ID
		focusInput = &t.input
	}
	if t.meta.RuntimeKind() == "dsh" && s.legacyDSHState() != legacyReady {
		t.err = s.legacyDSHMessage()
		if mode == "steer" {
			t.dropSteering(text)
		}
		restore()
		return
	}
	if run != nil {
		t.work = workOptions{}
		t.run = run
		text = run.prompt()
	}
	s.cancelQuotaRetry(t)
	quotaFollow := mode == quotaContinueMode
	t.quotaContinued = quotaFollow
	if quotaFollow {
		mode = ""
	}
	var delivered func(error)
	if restoreOnErr {
		delivered = s.trackQueuedSend(v, t, text)
	} else if t.chat.compacting {
		delivered = s.compactSent(t)
	}
	steerWhileRunning := mode == "steer" && t.session.Running()
	if !steerWhileRunning {
		s.forgetTurn(t)
		t.startTurn(s.nowT())
		if run == nil {
			// What the user wrote is theirs on the page at once, before the
			// runtime has it back.
			t.sending, t.sentUsers = text, userMessages(t.session.Entries)
		}
	}
	t.err = ""
	t.meta.UpdatedAt = time.Now().UTC()
	id, sid := v.ws.ID, t.meta.ID
	rtKind := t.meta.RuntimeKind()
	// Everything the goroutine needs of the task view is captured here:
	// mutating t off the UI thread races with it.
	copyCtx, copyDone := s.beginCopy(t)
	meta := t.meta
	wsRec := v.ws
	capture := s.chatSupported(v, t) && !steerWhileRunning && !s.chatWorkspaceBusy(v, t)
	s.saveTask(v, t)
	go func() {
		ctx := context.Background()
		if meta.PendingWorktree != nil {
			wt, werr := s.prepareDesktopCopy(copyCtx, &wsRec, sid, *meta.PendingWorktree)
			werr = s.finishCopy(v, t, copyCtx, wt, werr)
			copyDone()
			if werr != nil {
				if delivered != nil {
					delivered(werr)
				}
				s.post(func() {
					if !steerWhileRunning {
						t.starting = false
					}
					s.startEnded(v, t, false)
					if mode == "steer" {
						t.dropSteering(text)
					}
					if t.run == run {
						t.endWork("")
					}
					t.err = tx("创建独立副本失败：") + describe(werr)
					t.sending = ""
					if errors.Is(werr, context.Canceled) {
						t.err = tx("已停止创建独立副本")
					}
					s.finishCopyRemoval(v, t)
					if !restoreOnErr && t.input == "" {
						setDraft(&t.input, text)
					}
				})
				return
			}
			meta.Worktree, meta.PendingWorktree = wt, nil
		}
		var p *alrt.Process
		var err error
		if meta.Worktree != nil || meta.GitAction != "" {
			p, err = s.App.OpenTaskRuntime(ctx, id, &meta)
		} else {
			p, err = s.App.OpenSessionRuntime(ctx, id, sid, rtKind) // its own session layer in a non-git folder (ADR 0015)
		}
		if err == nil {
			s.post(func() {
				s.withLocalState(func() {
					t.runtimeID = p.ID
					if p.Spec.Worktree == "" {
						// v.runtimeID is the workspace's shared process
						// (previews use it); a worktree runtime is the task's own.
						v.runtimeID = p.ID
					}
					s.byRuntime[p.ID] = id
				})
			})
			// A restored session continues; a new one is created by prompt.
			p.Resume(ctx, sid)
			// A scheduled round may have been stopped while the process
			// was restarting. Do not submit it after the user took over.
			if run != nil && run.round > 1 {
				s.mu.Lock()
				cancelled := t.run != run || s.quitting.Load()
				s.mu.Unlock()
				if cancelled {
					s.post(func() {
						t.starting = false
						s.startEnded(v, t, false)
					})
					return
				}
			}
			prompt := text
			commitPins, abortPins := func() {}, func() {}
			// Automatic follow-ups must not take pins from a new draft.
			if !quotaFollow && meta.GitAction == "" && (run == nil || run.round == 1) && text != "/compact" {
				var prefix string
				var n int
				prefix, n, commitPins, abortPins = s.App.StageWorkspacePins(id)
				if n > 0 && prefix != "" {
					prompt = prefix + "\n\n" + text
				}
			}
			// An Index session takes the task's mode with every prompt:
			// the one it has now, for the user may have changed it while
			// the runtime started, when no session was there to take it.
			index := alrt.NormalizeKind(rtKind) == alrt.KindIndex
			opts := alrt.PromptOptions{Mode: mode}
			mark := ""
			if capture {
				mark = s.chatCheckpoint(wsRec.Dir, meta)
			}
			if index {
				opts.MessageID = mark
				opts.PermissionMode = s.permissionNow(t)
			}
			// A rebuilt session is told the conversation before it first.
			prompt, rebuiltSent := s.App.RebuiltPrompt(id, sid, prompt)
			_, err = p.PromptWith(ctx, sid, []any{map[string]string{"type": "text", "text": prompt}}, opts)
			if err == nil {
				rebuiltSent()
				if !index {
					s.App.MarkChatFiles(id, sid, mark, text)
				}
				commitPins()
				// A change made while the prompt was on its way raced it
				// to the session: send the latest after it.
				if index && s.permissionNow(t) != opts.PermissionMode {
					s.pushSessionMode(t, p.ID, sid)
				}
			} else {
				abortPins()
			}
		}
		if br := busyRestart(err); run == nil && br != nil &&
			s.App.WaitForRuntimeWithResult(id, sid, text, rtKind, 0, br.Proc, delivered) {
			// The runtime has to restart on the new spec and is busy with
			// other tasks: the message waits for it in the app and goes in
			// by itself when they are done, so nothing is lost and nothing
			// has to be sent again.
			s.post(func() {
				if !steerWhileRunning {
					t.starting = false
				}
				s.startEnded(v, t, false)
				if mode == "steer" {
					t.dropSteering(text)
				}
				t.err = ""
			})
			return
		}
		if delivered != nil {
			delivered(err)
		}
		s.post(func() {
			if !steerWhileRunning {
				t.starting = false
			}
			s.startEnded(v, t, err == nil)
			if err != nil {
				if mode == "steer" {
					t.dropSteering(text)
				}
				if t.run == run {
					t.endWork("")
				}
				t.err = describe(err)
				t.sending = ""
			}
		})
	}()
}

// busyRestart is the runtime that must restart before the task can run, when
// the first error says so; nil otherwise.
func busyRestart(err error) *alrt.BusyRestart {
	var br *alrt.BusyRestart
	if errors.As(err, &br) {
		return br
	}
	return nil
}

// startEnded ends a turn's start: a stop pressed while it started (stop)
// goes through now that the prompt is in (sent), and has nothing to stop
// when it did not go.
func (s *Shell) startEnded(v *wsView, t *taskView, sent bool) {
	if !t.stopOnStart {
		return
	}
	t.stopOnStart, t.stopping = false, false
	if sent {
		s.stop(v, t)
	}
}

// stop cancels a task's running turn. A turn still starting here has no
// session to cancel yet: it is stopped as soon as its prompt is in (send).
func (s *Shell) stop(v *wsView, t *taskView) {
	s.forgetTurn(t)
	t.endWork("")
	t.pendingImmediate = ""
	s.noteStop(v, t)
	if t.copyCancel != nil {
		t.copyCancel()
	}
	if t.starting && !t.session.Running() && !s.isRemote() {
		t.stopping, t.stopOnStart, t.err = true, true, ""
		return
	}
	if s.isRemote() {
		rc := s.remote.activeClient
		if rc == nil {
			return
		}
		t.stopping, t.err = true, ""
		wsID, sid := v.ws.ID, t.meta.ID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
			defer cancel()
			err := rc.Call(ctx, mesh.MethodTaskCancel, mesh.TaskCancelRequest{WorkspaceID: wsID, SessionID: sid}, nil)
			s.post(func() {
				if err != nil {
					t.stopping, t.err = false, tx("停不下来：")+describe(err)
					if t.pendingImmediate != "" {
						t.queued = append([]queuedMsg{{id: newID()[:8], text: t.pendingImmediate}}, t.queued...)
						t.pendingImmediate = ""
					}
				}
			})
		}()
		return
	}
	t.stopping, t.err = true, ""
	rt, sid := t.runtimeID, t.meta.ID
	if rt == "" {
		rt = v.runtimeID
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		err := s.App.CancelSession(ctx, rt, sid)
		cancel()
		s.post(func() {
			if err != nil {
				t.stopping, t.err = false, tx("停不下来：")+describe(err)
				if t.pendingImmediate != "" {
					t.queued = append([]queuedMsg{{id: newID()[:8], text: t.pendingImmediate}}, t.queued...)
					t.pendingImmediate = ""
				}
			}
		})
	}()
}

// removeTask takes a task off the list at once, with 撤销 for a few
// seconds before it is deleted (as forget). A worktree task with unmerged
// changes that cannot go comes back, with why and the way to discard them.
func (s *Shell) removeTask(v *wsView, t *taskView) {
	if t.copyCancel != nil {
		t.removeOnStop = true
		t.copyCancel()
		return
	}
	if t.starting || t.term != nil && t.term.launching {
		s.notice = tx("任务正在启动，请先停止再移除")
		return
	}
	if s.holdsEdits(v, t) {
		if d := s.space.sheet; d != nil {
			d.approved = false // asked again once the files are saved
		}
		return
	}
	if s.reviewSpaceRemoval(v, t, false) {
		return
	}
	if t.branch != nil && t.branch.saving {
		s.notice = tx("正在回退或分叉，请稍后再移除")
		return
	}
	t.endWork("")
	// A queued task goes at once: its queued prompt must be cancelled
	// before it can start, not after the undo window.
	if s.isRemote() || t.session.Running() || s.App.TaskQueued(v.ws.ID, t.meta.ID) {
		s.forget(v, t)
		return
	}
	key := v.ws.ID + "\x00" + t.meta.ID
	var meta tasks.Task
	at := -1
	for i, m := range s.index[v.ws.ID] {
		if m.ID == t.meta.ID {
			meta, at = m, i
		}
	}
	if s.hiddenTasks == nil {
		s.hiddenTasks = map[string]bool{}
	}
	s.hiddenTasks[key] = true
	s.holdWeb(v, t)
	s.removeTaskView(v, t)
	title := taskTitle(t)
	restore := func() {
		delete(s.hiddenTasks, key)
		delete(s.heldWeb, t)
		if v.tasks[t.meta.ID] != nil {
			return
		}
		v.tasks[t.meta.ID] = t
		if at >= 0 && !s.indexed(v.ws.ID, meta.ID) {
			idx := s.index[v.ws.ID]
			at = min(at, len(idx))
			s.index[v.ws.ID] = append(idx[:at:at], append([]tasks.Task{meta}, idx[at:]...)...)
		}
	}
	s.offerUndo(tx("已移除「")+clipRunes(title, 30)+"」", restore, func() {
		w, m := v.ws, t.meta
		gen := s.saves.next()
		keys := []string{draftKey(w.ID, m.ID), w.ID + "\x00" + m.ID, w.ID + "\x00" + m.ID + "\x00meta"}
		go func() {
			err := s.removeReviewed(keys, gen, &w, &m, false)
			s.post(func() {
				if err == nil {
					delete(s.hiddenTasks, key)
					s.withLocalState(func() { s.detachSpaceChildren(spaceRef(v, t)) })
					s.dropHeldWeb(t)
					return
				}
				// On the local device's state, even if the window has since
				// moved to a remote one.
				s.withLocalState(restore)
				t.err = describe(err)
				t.confirmDiscard = true
				s.notice = tx("没能移除「") + clipRunes(title, 30) + "」：" + describe(err)
			})
		}()
	})
}

// forget removes a task from the list. A worktree task keeps its worktree's
// unmerged changes safe: removing them needs discard.
func (s *Shell) forget(v *wsView, t *taskView) {
	s.forgetDiscard(v, t, false)
}

func (s *Shell) forgetDiscard(v *wsView, t *taskView, discard bool) {
	if discard && s.reviewSpaceRemoval(v, t, true) {
		return
	}
	if t.branch != nil && t.branch.saving {
		return
	}
	if s.isRemote() {
		s.askRemoteChange(v, t, true, discard)
		return
	}
	if t.session.Running() {
		return
	}
	w := v.ws
	meta := t.meta
	removed := func() {
		s.withLocalState(func() {
			s.removeTaskView(v, t)
			s.detachSpaceChildren(spaceRef(v, t))
		})
	}
	done := make(chan error, 1)
	gen := s.saves.next()
	keys := []string{draftKey(w.ID, meta.ID), w.ID + "\x00" + meta.ID, w.ID + "\x00" + meta.ID + "\x00meta"}
	go func() {
		done <- s.removeReviewed(keys, gen, &w, &meta, discard)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.err = describe(err)
			t.confirmDiscard = true
			return
		}
	default:
		// The delete is still in flight (stopping a runtime takes a
		// moment): finish it in the background.
		go func() {
			if err := <-done; err != nil {
				s.post(func() {
					t.err = describe(err)
					t.confirmDiscard = true
				})
				return
			}
			s.post(removed)
		}()
		return
	}
	removed()
}

func (s *Shell) removeTaskView(v *wsView, t *taskView) {
	s.forgetTurn(t)
	s.keepTaskEdits(v, t)
	// An undone removal does not arm it again: the idle period is over.
	t.cancelIdleCompact()
	t.term.closeHistory()
	delete(v.tasks, t.meta.ID)
	s.releaseUnusedWeb(v)
	s.markLayerSpaceStale(v.ws.ID)
	idx := s.index[v.ws.ID]
	for i := range idx {
		if idx[i].ID == t.meta.ID {
			s.index[v.ws.ID] = append(idx[:i], idx[i+1:]...)
			break
		}
	}
	if v.current == t.meta.ID {
		v.current = ""
	}
}

// mergeTask merges the task's worktree branch into the workspace.
func (s *Shell) mergeTask(v *wsView, t *taskView) {
	if s.isRemote() {
		s.askRemoteChange(v, t, false, false)
		return
	}
	t.endWork("")
	t.merging, t.err = true, ""
	w := v.ws
	meta := t.meta
	go func() {
		err := s.App.MergeTask(&w, &meta)
		s.post(func() {
			t.merging = false
			if err != nil && !s.reviewMergeError(w.ID, meta.ID, err) {
				t.err = describe(err)
			}
		})
	}()
}
