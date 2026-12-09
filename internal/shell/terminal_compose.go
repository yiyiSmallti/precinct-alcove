package shell

// Terminal sessions, phase 2 (ADR 0014「分期」): what the conversation view
// does beyond typing into the TUI. Claude's choices (AskUserQuestion) are
// answered on a card, through the PreToolUse hook; the 「/」 menu lists the
// program's commands and the user's own, and a command that opens a picker
// of the TUI's own switches to the terminal; images go with a message.
//
// Ways this can go wrong, and what guards against each:
//   - an answer reaches claude that the user did not give: the hook waits
//     for the card's 提交; 在终端里回答, or the program going away, leaves
//     the hook without an output, and the TUI asks itself;
//   - a picker command sent from the conversation leaves the user looking
//     at a view that cannot show the picker: such commands switch to the
//     terminal once sent;
//   - an image's path breaks on the way in (spaces in Alcove's data
//     folder): the copy sent is named plainly and its path escaped as a
//     drop into a terminal escapes it.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// termQuestion is a terminal session's question card: claude's
// AskUserQuestion, held at its PreToolUse hook until answered.
type termQuestion struct {
	tk           *taskView
	hook         *termsess.Hook
	input        json.RawMessage
	remoteCh     <-chan []alrt.Answer
	finishRemote func() ([]alrt.Answer, bool)
}

// terminalQuestion puts claude's AskUserQuestion on a card (UI thread); it
// reports false when the call carries no question this view can show.
func (s *Shell) terminalQuestion(v *wsView, tk *taskView, h *termsess.Hook) bool {
	var p struct {
		Input json.RawMessage `json:"tool_input"`
	}
	json.Unmarshal(h.Payload, &p)
	var in struct {
		Questions []struct {
			Question string `json:"question"`
			Header   string `json:"header"`
			Options  []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
			MultiSelect bool `json:"multiSelect"`
		} `json:"questions"`
	}
	if json.Unmarshal(p.Input, &in) != nil || len(in.Questions) == 0 {
		return false
	}
	req := alrt.QuestionRequest{RequestID: "term-q-" + newID()[:12], SessionID: tk.meta.ID}
	for i, q := range in.Questions {
		if strings.TrimSpace(q.Question) == "" {
			return false
		}
		qq := alrt.Question{ID: fmt.Sprint(i), Question: q.Question, Header: q.Header, MultiSelect: q.MultiSelect}
		for _, o := range q.Options {
			qq.Options = append(qq.Options, struct {
				Label       string `json:"label"`
				Description string `json:"description,omitempty"`
			}{o.Label, o.Description})
		}
		req.Questions = append(req.Questions, qq)
	}
	q := &question{runtimeID: "terminal:" + tk.meta.ID, req: req,
		choice: make([]int, len(req.Questions)), multi: make([][]bool, len(req.Questions)), custom: make([]string, len(req.Questions)),
		answer: make(chan []alrt.Answer, 1), cancel: make(chan struct{}),
		term: &termQuestion{tk: tk, hook: h, input: p.Input}}
	for i, qq := range req.Questions {
		q.multi[i] = make([]bool, len(qq.Options))
	}
	if s.App != nil {
		q.term.remoteCh, q.term.finishRemote = s.App.TrackExternalQuestion(v.ws.ID, q.runtimeID, req)
	}
	v.questions = append(v.questions, q)
	s.watchTermQuestion(v, tk, q)
	return true
}

// watchTermQuestion waits for the card's answer.
func (s *Shell) watchTermQuestion(v *wsView, tk *taskView, q *question) {
	go func() {
		select {
		case out := <-q.answer:
			if q.term.finishRemote != nil {
				if ans, won := q.term.finishRemote(); won {
					out = ans
				}
			}
			s.post(func() { s.withLocalState(func() { s.terminalQuestionAnswered(v, tk, q, out) }) })
		case ans := <-q.term.remoteCh:
			if q.term.finishRemote != nil {
				q.term.finishRemote()
			}
			s.post(func() { s.withLocalState(func() { s.terminalQuestionAnswered(v, tk, q, ans) }) })
		case <-q.cancel:
			if q.term.finishRemote != nil {
				q.term.finishRemote()
			}
		}
	}()
}

// terminalQuestionAnswered gives claude the user's answers as the hook's
// output, or (nil answers) leaves the question to the terminal.
func (s *Shell) terminalQuestionAnswered(v *wsView, tk *taskView, q *question, out []alrt.Answer) {
	dropQuestion(v, q)
	if out == nil {
		q.term.hook.Abstain()
		if tk.term != nil && tk.term.term != nil {
			tk.term.needsTerminal, tk.term.why = true, "在终端里回答它的提问"
			s.setTermView(v, tk, viewTerminal)
		}
		s.notifyTerminalRemote(v, tk, false)
		return
	}
	answers := map[string]string{}
	for i, a := range out {
		if i >= len(q.req.Questions) {
			break
		}
		picked := a.Selected
		if a.Custom != "" {
			picked = append(picked, a.Custom)
		}
		if len(picked) == 0 {
			// Nothing picked (a multiple choice left empty): claude would
			// go on with an empty answer; the card stays.
			q.answered = false
			if s.App != nil {
				q.term.remoteCh, q.term.finishRemote = s.App.TrackExternalQuestion(v.ws.ID, q.runtimeID, q.req)
			}
			v.questions = append(v.questions, q)
			s.watchTermQuestion(v, tk, q)
			return
		}
		answers[q.req.Questions[i].Question] = strings.Join(picked, ", ")
	}
	q.term.hook.Answer(termsess.QuestionAnswer(q.term.input, answers))
	s.notifyTerminalRemote(v, tk, false)
}

func dropQuestion(v *wsView, q *question) {
	for i, x := range v.questions {
		if x == q {
			v.questions = append(v.questions[:i], v.questions[i+1:]...)
			return
		}
	}
}

// dropTermQuestions takes tk's open questions away when its program goes:
// their hooks end without an answer.
func dropTermQuestions(v *wsView, tk *taskView) {
	kept := v.questions[:0]
	for _, q := range v.questions {
		if q.term != nil && q.term.tk == tk {
			close(q.cancel)
			q.term.hook.Abstain()
			continue
		}
		kept = append(kept, q)
	}
	v.questions = kept
}

// termCommands are the session's 「/」 commands, read once in the
// background the first time the menu shows.
func (s *Shell) termCommands(tk *taskView) []termsess.Command {
	ts := tk.term
	if ts.commands == nil && !ts.cmdLoading {
		ts.cmdLoading = true
		program, dir := tk.meta.Terminal.Program, ts.dir
		go func() {
			list := termsess.Commands(program, dir)
			s.post(func() { ts.commands, ts.cmdLoading = list, false })
		}()
	}
	return ts.commands
}

// slashMenu lists the commands matching what is typed after a 「/」 at the
// start of the composer; a click puts one in.
func (s *Shell) slashMenu(c *ui.Context, pal *palette, tk *taskView) {
	text := tk.input
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, " \n") {
		return
	}
	want := strings.ToLower(text[1:])
	var shown []termsess.Command
	for _, cmd := range s.termCommands(tk) {
		if strings.Contains(strings.ToLower(cmd.Name), want) {
			shown = append(shown, cmd)
		}
	}
	t := c.Theme()
	paperCard(c, pal).Key("slash-menu").Children(func() {
		ui.Column(c).MaxHeight(300).Children(func() {
			ui.Scroll(c).Children(func() {
				ui.Column(c).Padding(6).Children(func() {
					if len(shown) == 0 {
						msg := "没有匹配的命令"
						if tk.term.cmdLoading {
							msg = "正在读取命令…"
						}
						ui.Text(c, msg).FontSize(12.5).TextColor(pal.subtle).Padding(6, 8)
					}
					for _, cmd := range shown {
						name := "/" + cmd.Name
						r := ui.Row(c).Key("cmd:"+cmd.Name).Padding(7, 10).Gap(10).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).Focusable().Label(name).Transition(fade)
						if r.Hovered() {
							r.Background(pal.hover)
						}
						r.Children(func() {
							ui.Text(c, name).FontSize(13).Font(pal.mono).FontWeight(600).SingleLine().Shrink(0)
							ui.Text(c, cmd.Description).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							switch {
							case cmd.Custom:
								tag(c, pal, "自定义")
							case cmd.Terminal:
								tag(c, pal, "在终端里打开")
							}
						})
						if r.Clicked() {
							tk.input = name + " "
							refocusInput = &tk.input
						}
					}
				})
			})
		})
	})
}

// attachImage adds an image to the session's next message.
func (s *Shell) attachImage(tk *taskView, path string) {
	ts := tk.term
	for _, p := range ts.attach {
		if p == path {
			return
		}
	}
	ts.attach = append(ts.attach, path)
}

// pickImages asks for images to attach.
func (s *Shell) pickImages(tk *taskView) {
	if s.PickImages == nil {
		return
	}
	go func() {
		paths, err := s.PickImages()
		if err != nil || len(paths) == 0 {
			return
		}
		s.post(func() {
			for _, p := range paths {
				s.attachImage(tk, p)
			}
		})
	}()
}

// attachments shows the images waiting to go with the next message, each
// with a way to take it off.
func (s *Shell) attachments(c *ui.Context, pal *palette, tk *taskView) {
	ts := tk.term
	if len(ts.attach) == 0 {
		return
	}
	ui.Row(c).Key("attachments").Gap(8).Children(func() {
		for i, p := range ts.attach {
			ui.Row(c).Key("att:"+p).Gap(6).Padding(4, 6, 4, 4).AlignItems(ui.Center).Radius(10).Border(1, pal.hairline).Background(pal.content).Children(func() {
				if img := s.thumbFile(p); img != nil {
					ui.Box(c).Size(36, 36).Radius(6).Clip().Shrink(0).Children(func() { ui.Image(c, img).Fit(ui.Cover).Size(36, 36) })
				} else {
					ui.Icon(c, icImage).Size(16, 16).TextColor(pal.subtle)
				}
				ui.Text(c, filepath.Base(p)).FontSize(12).SingleLine().Ellipsis("…").MaxWidth(160)
				if smallIconButton(c, pal, icClose, "移除图片 "+filepath.Base(p)).Clicked() {
					ts.attach = append(ts.attach[:i:i], ts.attach[i+1:]...)
				}
			})
		}
	})
}

// thumbFile is an image file's picture, decoded once.
func (s *Shell) thumbFile(path string) ui.ImageSource {
	if s.thumbs == nil {
		s.thumbs = map[any][]ui.ImageSource{}
	}
	if t, ok := s.thumbs[path]; ok {
		return firstThumb(t)
	}
	var out []ui.ImageSource
	if b, err := os.ReadFile(path); err == nil && len(b) < 32<<20 {
		if img, err := ui.DecodeImage(b); err == nil {
			out = []ui.ImageSource{img}
		}
	}
	s.thumbs[path] = out
	return firstThumb(out)
}

func firstThumb(t []ui.ImageSource) ui.ImageSource {
	if len(t) == 0 {
		return nil
	}
	return t[0]
}

// entryThumbs draws the pictures of a user message, decoded once.
func (s *Shell) entryThumbs(c *ui.Context, e *events.Entry) {
	if len(e.Images) == 0 {
		return
	}
	if s.thumbs == nil {
		s.thumbs = map[any][]ui.ImageSource{}
	}
	imgs, ok := s.thumbs[e]
	if !ok {
		for _, b := range e.Images {
			if img, err := ui.DecodeImage(b); err == nil {
				imgs = append(imgs, img)
			}
		}
		s.thumbs[e] = imgs
	}
	ui.Row(c).Gap(6).Children(func() {
		ui.Spacer(c)
		for i, img := range imgs {
			ui.Box(c).Key(i).Size(96, 96).Radius(10).Clip().Shrink(0).Label("图片").Children(func() { ui.Image(c, img).Fit(ui.Cover).Size(96, 96) })
		}
	})
}

// sendAttachments copies the images waiting on tk into the session's
// folder and returns their paths as a drop puts them in the TUI's input,
// which both programs read as images to attach.
func (s *Shell) sendAttachments(tk *taskView) ([]string, error) {
	ts := tk.term
	if len(ts.attach) == 0 {
		return nil, nil
	}
	dir := filepath.Join(s.App.TerminalDir(tk.meta.ID), "attachments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var parts []string
	for _, p := range ts.attach {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("读不了图片 %s：%w", filepath.Base(p), err)
		}
		ext := strings.ToLower(filepath.Ext(p))
		if ext == "" {
			ext = ".png"
		}
		dst := filepath.Join(dir, newID()[:12]+ext)
		if err := os.WriteFile(dst, b, 0o600); err != nil {
			return nil, err
		}
		// With the space a drop leaves after it.
		parts = append(parts, dropEscape(dst)+" ")
	}
	ts.attach = nil
	return parts, nil
}

// dropEscape writes a path as a terminal writes a file dropped on it:
// spaces and shell characters escaped with a backslash (on Windows, where
// the backslash separates folders, as it is).
func dropEscape(p string) string {
	if runtime.GOOS == "windows" {
		return p
	}
	var b strings.Builder
	for _, r := range p {
		if strings.ContainsRune(" \\'\"()[]{}&;$`!*?<>|#~", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
