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
type chatIndex struct {
	grams  [64]uint64
	lines  []chatLine
	folded []string
}

func gram(a, b rune) (int, uint64) {
	v := (uint32(a) * 16777619) ^ uint32(b)
	return int(v>>6) & 63, 1 << (v & 63)
}

func (d *chatIndex) match(q string) string {
	if d == nil || q == "" {
		return ""
	}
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
			return singleLinePreview(string(rs[max(0, from-12):min(len(rs), from+utf8.RuneCountInString(q)+38)]))
		}
	}
	return ""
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
	var batch []indexJob
	active := make(map[string]bool)
	cold := func(key string, read func() []chatLine) string {
		active[key] = true
		if cache[key] == nil {
			cache[key] = &chatDocument{}
		}
		return cache[key].lookup(q, read, &batch)
	}
	var out []chatResult
	for _, w := range s.workspaces {
		v := s.views[w.ID]
		for _, meta := range s.index[w.ID] {
			key := "t:" + w.ID + "/" + meta.ID
			var snippet string
			title := meta.Title
			if v != nil && v.tasks[meta.ID] != nil {
				tk := v.tasks[meta.ID]
				snippet = tk.document().lookup(q, func() []chatLine { return s.indexTaskLines(tk) }, &batch)
				title = taskTitle(tk)
				delete(cache, key)
			} else if !s.isRemote() && s.App != nil && s.App.Tasks != nil {
				snippet = cold(key, func() []chatLine {
					var snap events.Snapshot
					if meta.Terminal != nil {
						snap, _ = s.App.LoadTerminalConversation(meta.ID)
					} else if s.App.Tasks.LoadTranscript(w.ID, meta.ID, &snap) != nil {
						return nil
					}
					tk := &taskView{meta: meta, session: events.NewSession(meta.ID)}
					tk.session.Restore(snap)
					return taskLines(tk)
				})
			}
			if snippet != "" {
				out = append(out, chatResult{key, title, s.wsName(w), snippet, w.ID, meta.ID, meta.UpdatedAt, func() {
					if v := s.view(w.ID); v != nil && s.indexed(w.ID, meta.ID) {
						if v.tasks[meta.ID] == nil {
							if s.isRemote() {
								return
							}
							s.addTask(v, meta)
						}
						s.openTask(v, meta.ID)
						tk := v.tasks[meta.ID]
						if tk.term != nil && tk.isTerminal() && termView(tk) == viewTerminal {
							// Navigation is not an acknowledgement of a trust/login prompt.
							tk.meta.Terminal.View = viewConversation
							s.saveTask(v, tk)
						}
						tk.chat.reader.openFind(q)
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
			var snippet string
			if cv, ok := s.bots.convs[page]; ok && (ct.Last == nil || cv.Last() != nil && cv.Last().ID == ct.Last.ID) {
				ch := s.botChatState(page)
				if ch.doc == nil || ch.docVersion != version || ch.doc.count != len(cv.Messages) {
					ch.doc, ch.docVersion = &chatDocument{count: len(cv.Messages)}, version
				}
				snippet = ch.doc.lookup(q, func() []chatLine {
					s.mu.Lock()
					defer s.mu.Unlock()
					return botLines(cv)
				}, &batch)
			} else if s.App != nil && s.App.Chats != nil {
				snippet = cold(version, func() []chatLine { cv, _ := s.App.BotConversation(ct.Home, ct.ID); return botLines(cv) })
			}
			if snippet != "" {
				out = append(out, chatResult{key, ct.Name, tx("联系人"), snippet, "", ct.ID, stamp, func() { s.openBotHistory(ct); s.botChatState(page).reader.openFind(q) }})
			}
		}
		for _, plugin := range s.plugins {
			name := plugin.Name
			key := "plugin:" + name
			var snippet string
			if ch := s.chats[name]; ch != nil {
				if ch.doc == nil || ch.doc.count != len(ch.entries) {
					ch.doc = &chatDocument{count: len(ch.entries)}
				}
				snippet = ch.doc.lookup(q, func() []chatLine {
					s.mu.Lock()
					defer s.mu.Unlock()
					return ch.lines()
				}, &batch)
			} else if s.App != nil {
				snippet = cold(key, func() []chatLine {
					ch := chat{byID: map[string]*chatEntry{}}
					ch.restore(s.App.LoadInbox(name))
					return ch.lines()
				})
			}
			if snippet != "" {
				out = append(out, chatResult{key, s.pluginTitle(name), tx("插件"), snippet, "", name, time.Time{}, func() { s.page = pageInbox + name; s.chat(name).visit.history = true; s.chat(name).reader.openFind(q) }})
			}
		}
	}
	for key := range cache {
		if !active[key] {
			delete(cache, key)
		}
	}
	if len(batch) > 0 {
		go s.indexBatch(q, batch)
	}
	return out
}

func (s *Shell) searchCommands(list []command, query string) []command {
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
		rows = append(rows, taskRow{key: "found:" + hit.key, id: hit.id, ws: hit.ws, wsName: hit.where, title: hit.title, botName: hit.where, state: tx("对话"), mark: markRest, group: groupOf(markRest, ""), body: hit.snippet, match: hit.snippet, updated: hit.updated, open: hit.open})
	}
	return rows
}
