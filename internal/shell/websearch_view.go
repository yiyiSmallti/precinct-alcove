package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

// searchForm is the settings page's 联网搜索 group: what is typed and not
// saved yet, and the last 试一下.
type searchForm struct {
	key, baseURL string // a search API's, as typed
	model        string // the searching model's name, as typed
	filledFor    string // the choice (WebSearch.Key) model and baseURL were filled from
	switching    bool   // a 搜索方式 switch is saving; cur is still the old choice
	confirmDrop  bool   // 删除 key was clicked once
	problem      string // App.WebSearchProblem, read on reload
	kept         map[string]bool
	testing      bool
	result, err  string
}

// searchKeysKept is which search APIs have a key kept.
func searchKeysKept(a *app.App) map[string]bool {
	out := map[string]bool{}
	for _, api := range credentials.SearchAPIs {
		if k, err := a.Creds.SearchKey(api.ID); err == nil && k != "" {
			out[api.ID] = true
		}
	}
	return out
}

// searchChoice is one way to search the select offers.
type searchChoice struct {
	label string
	ws    app.WebSearch // Kind and Credential; the rest is the form's
}

// searchChoices: dsh's own, each connected service whose models can
// search (an Anthropic Messages or OpenAI Responses service), and each
// search API.
func (s *Shell) searchChoices() []searchChoice {
	out := []searchChoice{{label: tx("不联网搜索")}}
	for _, cr := range s.creds {
		_, messages := credentials.SearchEndpoint(cr)
		_, responses := credentials.ResponsesSearchEndpoint(cr)
		if messages || responses {
			out = append(out, searchChoice{label: tx("用模型搜索 · ") + cr.Label, ws: app.WebSearch{Kind: app.SearchModel, Credential: cr.ID}})
		}
	}
	for _, api := range credentials.SearchAPIs {
		out = append(out, searchChoice{label: tx("搜索 API · ") + api.Name, ws: app.WebSearch{Kind: api.ID}})
	}
	seen := map[string]bool{}
	for i := range out {
		label := out[i].label
		for n := 2; seen[label]; n++ {
			label = fmt.Sprintf("%s（%d）", out[i].label, n)
		}
		seen[label] = true
		out[i].label = label
	}
	return out
}

// webSearchSettings is where tasks' web_search searches: dsh's own
// (DeepSeek), a model that searches, or a search API.
func (s *Shell) webSearchSettings(c *ui.Context, pal *palette) {
	t := c.Theme()
	cur := s.settings.WebSearch
	f := &s.search
	choices := s.searchChoices()
	pick := ""
	for _, ch := range choices {
		if ch.ws.Key() == cur.Key() {
			pick = ch.label
		}
	}
	if pick == "" {
		// The saved choice is gone (its service deleted or changed):
		// show it as such, so picking DeepSeek's own is a change.
		pick = tx("已失效的搜索方式")
		choices = append([]searchChoice{{label: pick, ws: cur}}, choices...)
	}
	defOpen := f.problem != "" || f.err != "" || f.testing || f.result != ""
	s.collapsibleGroup(c, pal, "model:websearch", tx("联网搜索"), pick, defOpen, func() {
		prefRowKey(c, pal, "model:websearch:kind", tx("搜索方式"), "", func() {
			var options []string
			for _, ch := range choices {
				options = append(options, ch.label)
			}
			if ui.Select(c, &pick, options).Label(tx("搜索方式")).Width(280).Changed() {
				for _, ch := range choices {
					if ch.label == pick {
						st := s.settings
						earlier := map[string]app.WebSearch{}
						for k, v := range st.WebSearchEarlier {
							earlier[k] = v
						}
						// What the old choice has now, cleared overrides too,
						// so switching back never brings back one removed.
						if cur.Model != "" || cur.BaseURL != "" {
							earlier[cur.Key()] = cur
						} else {
							delete(earlier, cur.Key())
						}
						next := ch.ws
						if was, ok := earlier[next.Key()]; ok {
							next.Model, next.BaseURL = was.Model, was.BaseURL
						}
						st.WebSearch, st.WebSearchEarlier = next, earlier
						s.searchGen++
						// The rows below wait for the save to reload the new
						// choice; the form is filled from it then.
						s.search = searchForm{kept: f.kept, switching: true}
						s.saveSettings(st)
						break
					}
				}
			}
		})
		if f.switching {
			return
		}
		if f.filledFor != cur.Key() {
			f.model, f.baseURL, f.filledFor = cur.Model, cur.BaseURL, cur.Key()
		}
		switch {
		case cur.Kind == app.SearchModel:
			def := ""
			for _, cr := range s.creds {
				if cr.ID == cur.Credential {
					def = credentials.ModelOf(cr)
				}
			}
			prefRowKey(c, pal, "model:websearch:model", tx("搜索用的模型"), "", func() {
				textField(c, pal, &f.model, btnM, true).Placeholder(def).Width(prefFieldW).Shrink(1).MinWidth(0)
				if strings.TrimSpace(f.model) != cur.Model && button(c, btnSecondary, tx("保存")).Clicked() {
					st := s.settings
					st.WebSearch.Model = strings.TrimSpace(f.model)
					s.saveSettings(st)
				}
			})
		case cur.Kind != "":
			api, _ := credentials.SearchAPIOf(cur.Kind)
			hint := ""
			if f.kept[api.ID] {
				hint = tx("已保存")
			}
			setKey := func(key string) {
				id := api.ID
				go func() {
					err := s.App.Creds.SetSearchKey(id, key)
					s.reload()
					if err != nil {
						s.post(func() { s.notice = tx("无法保存搜索的 API 密钥：") + describe(err) })
					}
				}()
			}
			prefRowKey(c, pal, "model:websearch:key", tx("API 密钥"), hint, func() {
				textField(c, pal, &f.key, btnM, true).Password().Placeholder(api.Name + tx(" 的 API 密钥")).Width(prefFieldW).Shrink(1).MinWidth(0)
				if strings.TrimSpace(f.key) != "" && button(c, btnSecondary, tx("保存")).Clicked() {
					key := strings.TrimSpace(f.key)
					f.key, f.confirmDrop = "", false
					setKey(key)
				}
				if f.kept[api.ID] && strings.TrimSpace(f.key) == "" {
					b := removalButton(c, tx("删除"))
					if f.confirmDrop {
						b = smallButton(c, btnDanger, tx("确认删除"))
					}
					if b.Clicked() {
						if f.confirmDrop {
							f.confirmDrop = false
							setKey("")
						} else {
							f.confirmDrop = true
						}
					}
				}
			})
			prefRowKey(c, pal, "model:websearch:url", tx("接口地址"), "", func() {
				textField(c, pal, &f.baseURL, btnM, true).Placeholder(api.Base).Width(prefFieldW).Shrink(1).MinWidth(0)
				if strings.TrimSpace(f.baseURL) != cur.BaseURL && button(c, btnSecondary, tx("保存")).Clicked() {
					st := s.settings
					st.WebSearch.BaseURL = strings.TrimRight(strings.TrimSpace(f.baseURL), "/")
					s.saveSettings(st)
				}
			})
		}
		ui.Row(c).Padding(12, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			switch {
			case f.problem != "":
				ui.Text(c, f.problem+tx("。请重新选择可用的搜索方式；DeepSeek 自带搜索仅 Index 可用。")).FontSize(12).TextColor(t.Danger).Grow(1).MinWidth(0)
			case f.err != "":
				ui.Text(c, f.err).FontSize(12).TextColor(t.Danger).Grow(1).MinWidth(0)
			case f.result != "":
				ui.Text(c, f.result).FontSize(12).TextColor(pal.subtle).Grow(1).MinWidth(0)
			default:
				ui.Spacer(c)
			}
			label := tx("试一下")
			if f.testing {
				label = tx("正在搜…")
			}
			if usableButton(c, btnPrimary, label, cur.Kind != "" && f.problem == "" && !f.testing).Clicked() {
				f.testing, f.err, f.result = true, "", ""
				ws, gen := cur, s.searchGen
				go func() {
					hits, err := s.App.TestWebSearch(context.Background(), ws, tx("DeepSeek 官网"))
					s.post(func() {
						if gen != s.searchGen {
							return // the choice changed meanwhile; its own form is up
						}
						f.testing = false
						if s.settings.WebSearch != ws {
							return // its model or address changed meanwhile
						}
						if err != nil {
							f.err = tx("没搜成：") + describe(err)
							return
						}
						var b strings.Builder
						fmt.Fprintf(&b, tx("搜成了，%d 条结果："), len(hits))
						for i, h := range hits {
							if i == 3 {
								b.WriteString("……")
								break
							}
							if i > 0 {
								b.WriteString("；")
							}
							b.WriteString(h.URL)
						}
						f.result = b.String()
					})
				}()
			}
		})
	})
}

// searchUI is the web search settings' state kept on Shell.
type searchUI struct {
	search    searchForm
	searchGen int // counts 搜索方式 switches; a 试一下 from before one is dropped
}
