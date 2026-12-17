package shell

import "slices"

func (s *Shell) saveTaskDraft(ws string, t *taskView) {
	files := composerAttach[&t.input]
	if t.term != nil && !t.isACP() {
		files = t.term.attach
	}
	queue := t.queued
	if len(t.chat.inFlight) != 0 {
		queue = slices.Concat(t.chat.inFlight, queue)
	}
	s.saveDraft(ws, t.meta.ID, &t.input, files, queue, t.pendingImmediate, &t.chat.saved)
}

// The tray no longer offers edits once submission starts. Until the runtime
// actually accepts the prompt, keep it in the restart snapshot, including
// across a model change that hands delivery to the app's runtime wait list.
func (s *Shell) trackQueuedSend(v *wsView, t *taskView, text string) func(error) {
	q := queuedMsg{id: newID(), text: text}
	t.chat.inFlight = append(t.chat.inFlight, q)
	return func(err error) {
		// Keep failed messages in the snapshot until the window can also
		// remove their steering indicator. Success must be durable even if
		// the window has already stopped processing posted callbacks.
		apply := s.now
		if err != nil {
			apply = s.post
		}
		apply(func() {
			i := slices.Index(t.chat.inFlight, q)
			if i < 0 {
				return
			}
			t.chat.inFlight = slices.Delete(t.chat.inFlight, i, i+1)
			if err != nil {
				t.queued = append([]queuedMsg{q}, t.queued...)
				t.err = describe(err)
			}
			// A window may not draw another frame before quitting.
			if v.tasks[t.meta.ID] == t && s.App != nil && s.App.Tasks != nil && s.App.Tasks.Dir != "" && !s.quitting.Load() {
				s.saveTaskDraft(v.ws.ID, t)
			}
		})
	}
}

// Only resume a drain deferred by an actual, successful turn end. Merely
// opening a restored queue, stopping a turn, or editing it must not run it.
func (s *Shell) resumeEditedQueue(v *wsView, t *taskView) {
	if !t.chat.resumeQueue || t.chat.editing != "" || t.chat.deleting != "" {
		return
	}
	t.chat.resumeQueue = false
	if t.starting || t.session.Running() || t.stopping || s.quitting.Load() || s.waitingFor(v, t) {
		return
	}
	if text := t.nextQueuedOnIdle(); text != "" {
		s.sendWithModeOpts(v, t, text, "", true)
	}
}
