package shell

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type chatTools struct {
	files mentionCatalog
	cold  map[string]*chatDocument
	idle  idlePreference
}

// Local, disposable bigram index. A missing bit rules out the document.
// Verify candidates against the folded text, so collisions never add hits.
// Keep no second permanent copy when a conversation is deleted.
type chatDocument struct {
	grams          [64]uint64
	lines          []chatLine
	folded         []string
	count          int
	tail           *events.Entry
	last           string
	query, snippet string
}

func gram(a, b rune) (int, uint64) {
	v := (uint32(a) * 16777619) ^ uint32(b)
	return int(v>>6) & 63, 1 << (v & 63)
}

func indexLines(lines []chatLine) *chatDocument {
	d := &chatDocument{lines: lines}
	for _, l := range lines {
		f := strings.ToLower(l.text)
		d.folded = append(d.folded, f)
		var prev rune
		for i, r := range f {
			if i != 0 {
				slot, bit := gram(prev, r)
				d.grams[slot] |= bit
			}
			prev = r
		}
	}
	return d
}

func (d *chatDocument) match(q string) string {
	if d == nil || q == "" {
		return ""
	}
	if d.query == q {
		return d.snippet
	}
	d.query, d.snippet = q, ""
	var prev rune
	for i, r := range q {
		if i != 0 {
			slot, bit := gram(prev, r)
			if d.grams[slot]&bit == 0 {
				return ""
			}
		}
		prev = r
	}
	for i, text := range d.folded {
		if at := strings.Index(text, q); at >= 0 {
			from := utf8.RuneCountInString(text[:at])
			rs := []rune(d.lines[i].text)
			d.snippet = singleLinePreview(string(rs[max(0, from-12):min(len(rs), from+utf8.RuneCountInString(q)+38)]))
			return d.snippet
		}
	}
	return ""
}

func (t *taskView) document() *chatDocument {
	es := displayEntries(t)
	if len(es) == 0 {
		return nil
	}
	tail := es[len(es)-1]
	d := t.chat.search
	if d == nil || d.count != len(es) || d.tail != tail || d.last != tail.Text {
		d = indexLines(taskLines(t))
		d.count, d.tail, d.last = len(es), tail, tail.Text
		t.chat.search = d
	}
	return d
}

func (ch *chat) lines() []chatLine {
	var lines []chatLine
	for _, e := range ch.entries {
		if e.out != nil {
			lines = append(lines, chatLine{"out:" + e.out.id, e.out.text, true})
		} else if e.item != nil {
			text := e.item.Text
			if card := e.item.Card; card != nil {
				text += "\n" + card.Title + "\n" + card.Body
			}
			lines = append(lines, chatLine{"in:" + e.item.ID, text, false})
		}
	}
	return lines
}

type chatResult struct {
	key, title, where, snippet, ws, id string
	updated                            time.Time
	open                               func()
}

// Read unopened sessions in one background batch, never starting a runtime
// or marking a conversation read. Live views always supersede these entries.
func (s *Shell) searchChats(query string) []chatResult {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	if s.chatTools.cold == nil {
		s.chatTools.cold = map[string]*chatDocument{}
	}
	cache := s.chatTools.cold
	type request struct {
		key  string
		read func() []chatLine
	}
	var batch []request
	active := make(map[string]bool)
	cold := func(key string, read func() []chatLine) *chatDocument {
		active[key] = true
		if _, ok := cache[key]; !ok {
			cache[key] = nil
			batch = append(batch, request{key, read})
		}
		return cache[key]
	}
	var out []chatResult
	for _, w := range s.workspaces {
		v := s.views[w.ID]
		for _, meta := range s.index[w.ID] {
			key := "t:" + w.ID + "/" + meta.ID
			var d *chatDocument
			title := meta.Title
			if v != nil && v.tasks[meta.ID] != nil {
				tk := v.tasks[meta.ID]
				d = tk.document()
				title = taskTitle(tk)
				delete(cache, key)
			} else if !s.isRemote() && s.App != nil && s.App.Tasks != nil {
				d = cold(key, func() []chatLine {
					var snap events.Snapshot
					if s.App.Tasks.LoadTranscript(w.ID, meta.ID, &snap) != nil {
						return nil
					}
					tk := &taskView{meta: meta, session: events.NewSession(meta.ID)}
					tk.session.Restore(snap)
					return taskLines(tk)
				})
			}
			if snippet := d.match(q); snippet != "" {
				out = append(out, chatResult{key, title, s.wsName(w), snippet, w.ID, meta.ID, meta.UpdatedAt, func() {
					if v := s.view(w.ID); v != nil && s.indexed(w.ID, meta.ID) {
						if v.tasks[meta.ID] == nil {
							if s.isRemote() {
								return
							}
							s.addTask(v, meta)
						}
						s.openTask(v, meta.ID)
						v.tasks[meta.ID].chat.reader.openFind(q)
					}
				}})
			}
		}
	}
	if !s.isRemote() {
		for _, ct := range s.bots.contacts {
			if ct.ID == bots.IndexID || ct.Source == bots.SourceLocalAgent {
				continue
			}
			page := botPage(ct.Home, ct.ID)
			key := "bot:" + page
			var stamp time.Time
			version := key
			if ct.Last != nil {
				stamp = ct.Last.TS
				version += ct.Last.ID + stamp.String()
			}
			var d *chatDocument
			if cv, ok := s.bots.convs[page]; ok && (ct.Last == nil || cv.Last() != nil && cv.Last().ID == ct.Last.ID) {
				ch := s.botChatState(page)
				if ch.doc == nil || ch.docVersion != version || len(ch.doc.lines) != len(cv.Messages) {
					ch.doc, ch.docVersion = indexLines(botLines(cv)), version
				}
				d = ch.doc
			} else if s.App != nil && s.App.Chats != nil {
				d = cold(version, func() []chatLine { cv, _ := s.App.BotConversation(ct.Home, ct.ID); return botLines(cv) })
			}
			if snippet := d.match(q); snippet != "" {
				out = append(out, chatResult{key, ct.Name, "联系人", snippet, "", ct.ID, stamp, func() { s.openBot(ct); s.botChatState(page).reader.openFind(q) }})
			}
		}
		for _, plugin := range s.plugins {
			name := plugin.Name
			key := "plugin:" + name
			var doc *chatDocument
			if ch := s.chats[name]; ch != nil {
				if ch.doc == nil || len(ch.doc.lines) != len(ch.entries) {
					ch.doc = indexLines(ch.lines())
				}
				doc = ch.doc
			} else if s.App != nil {
				doc = cold(key, func() []chatLine {
					ch := chat{byID: map[string]*chatEntry{}}
					ch.restore(s.App.LoadInbox(name))
					return ch.lines()
				})
			}
			if snippet := doc.match(q); snippet != "" {
				out = append(out, chatResult{key, s.pluginTitle(name), "插件", snippet, "", name, time.Time{}, func() { s.page = pageInbox + name; s.chat(name).reader.openFind(q) }})
			}
		}
	}
	for key := range cache {
		if !active[key] {
			delete(cache, key)
		}
	}
	if len(batch) > 0 {
		go func() {
			for _, req := range batch {
				doc := indexLines(req.read())
				s.post(func() {
					if old, ok := cache[req.key]; ok && old == nil {
						cache[req.key] = doc
					}
				})
			}
		}()
	}
	return out
}

func (s *Shell) chatCommands(list []command, query string) []command {
	for _, hit := range s.searchChats(query) {
		list = append(list, command{key: "text:" + hit.key, icon: icChat, title: hit.title, sub: hit.where + " · " + hit.snippet, run: hit.open})
	}
	return list
}

func (s *Shell) boardMatches(rows []taskRow) []taskRow {
	if strings.TrimSpace(s.boardSearch) == "" {
		return rows
	}
	rows = append([]taskRow(nil), rows...)
	byKey := map[string]int{}
	for i, r := range rows {
		byKey[r.key] = i
	}
	for _, hit := range s.searchChats(s.boardSearch) {
		if i, ok := byKey[hit.key]; ok {
			rows[i].match = hit.snippet
			rows[i].open = hit.open
			continue
		}
		rows = append(rows, taskRow{key: "found:" + hit.key, id: hit.id, ws: hit.ws, wsName: hit.where, title: hit.title, botName: hit.where, state: "对话", mark: markRest, group: groupOf(markRest, ""), body: hit.snippet, match: hit.snippet, updated: hit.updated, open: hit.open})
	}
	return rows
}
