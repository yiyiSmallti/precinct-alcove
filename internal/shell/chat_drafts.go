package shell

import (
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

type draftSnapshot struct {
	failed          *atomic.Bool
	retryAt         time.Time
	text, immediate string
	queue           []queuedMsg
	files           []string
	preview         string
	previewFiles    []string
}

type chatState struct {
	idle                        *idleCompact
	compacted                   string
	compacting                  bool
	saved                       draftSnapshot
	inFlight                    []queuedMsg
	resumeQueue                 bool
	editing, editText, deleting string
	reader                      chatReader
	editor                      chatEditor
	search                      *chatDocument
	seen                        chatSeen
	next                        nextPrompt
}

func draftKey(ws, id string) string { return ws + "\x00" + id + "\x00composer" }

// A pending interrupt resumes as a normal waiting message. Never replay a
// possibly accepted steer or automatically run a command at launch.
func (s *Shell) restoreComposer(ws, id string, input *string, queue *[]queuedMsg, last *draftSnapshot) {
	if s.isRemote() || s.App == nil || s.App.Tasks == nil {
		return
	}
	d, err := s.App.Tasks.LoadComposer(ws, id)
	if err != nil {
		s.notice = tx("读取草稿失败：") + describe(err)
		return
	}
	*input = d.Draft
	s.restoreImages(d.Files)
	s.restoreImages(d.PreviewFiles)
	if len(d.Files) > 0 {
		composerAttach[input] = d.Files
	}
	if queue != nil {
		if d.Preview != "" || len(d.PreviewFiles) > 0 {
			in := s.previewDraft("t:" + ws + "/" + id)
			*in = d.Preview
			if len(d.PreviewFiles) > 0 {
				composerAttach[in] = d.PreviewFiles
			}
			last.preview, last.previewFiles = d.Preview, slices.Clone(d.PreviewFiles)
		}
		for _, q := range d.Queue {
			if q.ID != "" && q.Text != "" {
				*queue = append(*queue, queuedMsg{id: q.ID, text: q.Text})
			}
		}
		last.queue = slices.Clone(*queue)
	}
	last.text, last.files = d.Draft, slices.Clone(d.Files)
}

func (s *Shell) saveDraft(ws, id string, input *string, files []string, queue []queuedMsg, immediate string, last *draftSnapshot) {
	var preview string
	var extras []string
	if id != "" && s.previewDrafts != nil {
		if in := s.previewDrafts["t:"+ws+"/"+id]; in != nil {
			preview, extras = *in, composerAttach[in]
		}
	}
	if preview == last.preview && slices.Equal(extras, last.previewFiles) && *input == last.text && immediate == last.immediate && slices.Equal(queue, last.queue) && slices.Equal(files, last.files) {
		if last.failed == nil || !last.failed.Load() || (!s.quitting.Load() && time.Now().Before(last.retryAt)) {
			return
		}
	}
	// The snapshot deduplicates writes in flight. A failure belongs only to
	// that generation and is visible even if the window stops draining Post.
	failed := new(atomic.Bool)
	*last = draftSnapshot{failed: failed, retryAt: time.Now().Add(2 * time.Second), text: *input, immediate: immediate, queue: slices.Clone(queue), files: slices.Clone(files), preview: preview, previewFiles: slices.Clone(extras)}
	d := tasks.Composer{Draft: *input, Files: last.files, Preview: preview, PreviewFiles: last.previewFiles}
	if immediate != "" {
		d.Queue = append(d.Queue, tasks.PendingMessage{ID: newID()[:8], Text: immediate})
	}
	for _, q := range queue {
		d.Queue = append(d.Queue, tasks.PendingMessage{ID: q.id, Text: q.text})
	}
	s.saves.background(draftKey(ws, id), s.saves.next(), func() {
		if err := s.App.Tasks.SaveComposer(ws, id, d); err != nil {
			failed.Store(true)
			s.post(func() {
				if last.failed == failed {
					s.notice = tx("保存草稿和排队消息失败：") + describe(err)
					// The user may not type again. Wake the window for a
					// retry without keeping a removed task alive.
					if s.Post != nil && !s.quitting.Load() {
						time.AfterFunc(time.Until(last.retryAt), func() {
							if !s.quitting.Load() {
								s.Post(func() {})
							}
						})
					}
				}
			})
		}
	})
}

// Also capture background turns: the active composer need not own the queue
// that drained or received a failed send.
func (s *Shell) flushDrafts() {
	if s.App == nil || s.App.Tasks == nil || s.App.Tasks.Dir == "" || s.isRemote() && s.remote.local == nil {
		return
	}
	s.withLocalState(func() {
		for ws, v := range s.views {
			s.saveDraft(ws, "", &v.draft, composerAttach[&v.draft], nil, "", &v.savedDraft)
			for _, t := range v.tasks {
				s.saveTaskDraft(ws, t)
			}
		}
	})
}

func (t *taskView) moveQueued(id string, delta int) {
	for i, q := range t.queued {
		j := i + delta
		if q.id == id && j >= 0 && j < len(t.queued) {
			t.queued[i], t.queued[j] = t.queued[j], q
			return
		}
	}
}

func (t *taskView) editQueued(id, text string) {
	for i, q := range t.queued {
		if q.id == id {
			t.queued[i].text = text
			break
		}
	}
	t.chat.editing, t.chat.editText = "", ""
}

func (s *Shell) queueTools(c *ui.Context, pal *palette, t *taskView, q queuedMsg) {
	st := &t.chat
	if st.deleting == q.id {
		if smallButton(c, btnGhost, tx("取消")).Clicked() {
			st.deleting = ""
		}
		if smallButton(c, btnSecondary, tx("确认删除")).Clicked() {
			s.removeQueued(t, q.id)
			st.deleting = ""
		}
		return
	}
	b := iconButton(c, pal, icMore, tx("管理排队消息"), false)
	b.PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(tx("编辑消息")).Disabled(st.editing != "").Chosen() {
			st.editing, st.editText = q.id, q.text
		}
		if m.Item(tx("上移")).Disabled(t.queued[0].id == q.id).Chosen() {
			t.moveQueued(q.id, -1)
		}
		if m.Item(tx("下移")).Disabled(t.queued[len(t.queued)-1].id == q.id).Chosen() {
			t.moveQueued(q.id, 1)
		}
		if m.Item(tx("删除消息…")).Chosen() {
			st.deleting = q.id
		}
	})
}

func (t *taskView) queueEditor(c *ui.Context) {
	st := &t.chat
	bareArea(c, &st.editText, composerFont, 1).Label(tx("编辑排队消息")).Grow(1).MinWidth(0).AutoFocus()
	if smallButton(c, btnGhost, tx("取消")).Clicked() {
		st.editing, st.editText = "", ""
	}
	if smallButton(c, btnPrimary, tx("保存")).Disabled(strings.TrimSpace(st.editText) == "").Clicked() {
		t.editQueued(st.editing, st.editText)
	}
}

func queueTray(c *ui.Context, n int, rows func()) {
	box := ui.Column(c).Key("queue").Gap(4)
	if n <= 3 {
		box.Children(rows)
		return
	}
	box.MaxHeight(160).Children(func() { ui.Scroll(c).Children(func() { ui.Column(c).Gap(4).Children(rows) }) })
}

func (s *Shell) queueHint(v *wsView, t *taskView) string {
	if !t.session.Running() && !t.starting {
		return tx("发送后不能撤回")
	}
	if !s.indexTask(v, t) {
		return tx("将中断当前回合并发送")
	}
	return tx("插入后不能撤回")
}
