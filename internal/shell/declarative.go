package shell

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Declarative UI schema v1 (SPEC 3.2): settings_page. The host renders the
// page; the plugin only sees what the user submits, through onUiAction:
//
//	action "submit"      the page's 保存 button
//	action <button id>   a button field
//
// both with payload { values: { <field id>: value } }: text, textarea → string,
// toggle → bool, select → the option's value, secretRef → { ref } (only when
// the user entered a new secret; the value itself goes to the system
// credential store and never to the plugin).

type settingsPage struct {
	Title    string            `json:"title"`
	Sections []settingsSection `json:"sections"`
	// Submit false drops the page's 保存, for pages whose buttons submit
	// the values themselves.
	Submit *bool `json:"submit"`
	// Layout "wide" lets the page fill the sheet instead of a reading
	// column, for boards.
	Layout string `json:"layout"`
}

// hasSave reports whether the page draws its own 保存 at the foot: that is
// the page's one main action, so its sections keep to 次要.
func (p settingsPage) hasSave() bool {
	if p.Submit != nil && !*p.Submit {
		return false
	}
	for _, sec := range p.Sections {
		for _, fd := range sec.Fields {
			if fd.Type != "button" {
				return true
			}
		}
	}
	return false
}

type settingsSection struct {
	Title       string          `json:"title"`
	Caption     string          `json:"caption"` // card: short facts under the title
	Description string          `json:"description"`
	Display     string          `json:"display"`     // "card": one small card in a grid
	Icon        string          `json:"icon"`        // card: a sidebar_item icon name
	Collapsible bool            `json:"collapsible"` // starts collapsed behind a disclosure row
	Fields      []settingsField `json:"fields"`
	// Status is the item's state in a list (overdue, done), drawn by the host
	// as a line icon: the data says what it is, not how it looks.
	Status string `json:"status"`

	// Flow pages (SPEC 3.2, settings_page v1.1). Display also takes
	// "hero", "lanes", "timeline", "list" and "diff"; place "main" or
	// "aside" puts the section in the page's two columns.
	Place   string      `json:"place"`
	Tone    string      `json:"tone"`
	Chips   []chip      `json:"chips"`
	Lanes   []lane      `json:"lanes"`
	Entries []flowEntry `json:"entries"`
	Lines   []flowLine  `json:"lines"`
}

// chip is a short word on a capsule of its tone: a state, a kind.
type chip struct {
	Label string `json:"label"`
	Tone  string `json:"tone"`
}

// lane is a column of a board; clicking an item sends its id as a button
// would.
type lane struct {
	Title string `json:"title"`
	Tone  string `json:"tone"`
	Empty string `json:"empty"`
	// Count, when set, is how many the lane holds: more than its items when
	// the plugin shows only the first few.
	Count *int       `json:"count"`
	Items []laneItem `json:"items"`
}

type laneItem struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Caption string `json:"caption"`
	Person  string `json:"person"`
	Note    string `json:"note"`
	Tone    string `json:"tone"`
	Chips   []chip `json:"chips"`
}

// flowEntry is a row of a list or a step of a timeline.
type flowEntry struct {
	Title   string `json:"title"`
	Caption string `json:"caption"`
	Text    string `json:"text"`
	Person  string `json:"person"`
	Tone    string `json:"tone"`
	Chips   []chip `json:"chips"`
}

// flowLine is a line of a diff section: op is add, remove or context.
type flowLine struct {
	Op   string `json:"op"`
	Text string `json:"text"`
}

type settingsField struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"` // text | textarea | secretRef | toggle | select | button
	Label       string          `json:"label"`
	Help        string          `json:"help"`
	Placeholder string          `json:"placeholder"`
	Value       json.RawMessage `json:"value"`
	Options     []fieldOption   `json:"options"`
	Style       string          `json:"style"`    // button: primary | danger
	Display     string          `json:"display"`  // button: check draws it as the row's leading tick
	Disabled    bool            `json:"disabled"` // button: drawn but not pressable, Help saying why
	// Action, on a select, is sent as a button's id when the choice
	// changes, so a switcher needs no button of its own.
	Action string `json:"action"`
}

// fieldOption is "value" or { value, label }.
type fieldOption struct{ Value, Label string }

func (o *fieldOption) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		o.Value, o.Label = s, s
		return nil
	}
	var v struct{ Value, Label string }
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v.Label == "" {
		v.Label = v.Value
	}
	o.Value, o.Label = v.Value, v.Label
	return nil
}

// settingsForm is the user's edits of one settings_page contribution.
type settingsForm struct {
	raw    string // the contribution the form was built from
	page   settingsPage
	values map[string]*fieldValue
	open   map[string]bool // collapsible sections currently expanded, by key
	dirty  bool
	busy   bool
	status string
	err    string
	// mainUsed is set once this frame has drawn the page's one 主要 button:
	// the first button that asks for it, and no other.
	mainUsed bool
	// confirm is the dangerous button whose second press does it. The first
	// press only asks, in its own words.
	confirm string
	// gone holds the rows a 删除 has taken off the page and can still put
	// back: they are hidden here, and the removal is sent when the undo
	// notice ends.
	gone map[string]bool
}

type fieldValue struct {
	text   string // text, textarea, secretRef (new secret), select (option label)
	on     bool   // toggle
	hasRef bool   // secretRef: the plugin already has one stored
}

// pluginForm returns the form for c, rebuilt when the plugin changed the
// contribution and the user has no unsaved edits.
func (s *Shell) pluginForm(plugin string, c sidecar.Contribution) *settingsForm {
	key := plugin + "#" + c.ID
	f := s.forms[key]
	// A market refresh replaces the cards even when the user is editing the
	// source address. Keep that draft local until they submit it themselves.
	market := plugin == marketPlugin && c.ID == "market"
	if f != nil && (f.raw == string(c.Raw) || (f.dirty && !market) || f.busy) {
		return f
	}
	var draft *fieldValue
	if market && f != nil && f.dirty {
		draft = f.values["index"]
	}
	var prevOpen map[string]bool
	if f != nil {
		prevOpen = f.open
	}
	if prevOpen == nil {
		prevOpen = map[string]bool{}
	}
	f = &settingsForm{raw: string(c.Raw), values: map[string]*fieldValue{}, open: prevOpen}
	json.Unmarshal(c.Raw, &f.page)
	for _, sec := range f.page.Sections {
		for _, fd := range sec.Fields {
			v := &fieldValue{}
			switch fd.Type {
			case "text", "textarea":
				json.Unmarshal(fd.Value, &v.text)
			case "toggle":
				json.Unmarshal(fd.Value, &v.on)
			case "select":
				var val string
				json.Unmarshal(fd.Value, &val)
				labels := optionLabels(fd.Options)
				for i, o := range fd.Options {
					if o.Value == val {
						v.text = labels[i]
						break
					}
				}
				if v.text == "" && len(labels) > 0 {
					v.text = labels[0]
				}
			case "secretRef":
				v.hasRef = len(fd.Value) > 0 && string(fd.Value) != "null" && string(fd.Value) != `""`
			}
			f.values[fd.ID] = v
		}
	}
	if draft != nil && f.values["index"] != nil {
		f.values["index"], f.dirty = draft, true
	}
	s.forms[key] = f
	return f
}

// runtimeInstallTimeout bounds a plugin UI action that downloads or installs a
// managed runtime, matching internal/app/runtime_autoinstall.go.
const runtimeInstallTimeout = 10 * time.Minute

func uiActionTimeout(action string) time.Duration {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "install", "install_managed", "install-managed", "install_runtime", "install-runtime", "reinstall", "update":
		return runtimeInstallTimeout
	}
	return callTimeout
}

// submit sends the form's values with action; new secrets are stored first
// and replaced by their references.
func (s *Shell) submit(plugin, id string, f *settingsForm, action string) {
	s.submitWithTimeout(plugin, id, f, action, uiActionTimeout(action))
}

func (s *Shell) submitWithTimeout(plugin, id string, f *settingsForm, action string, timeout time.Duration) {
	if timeout <= 0 {
		timeout = callTimeout
	}
	type secret struct{ field, value string }
	values := map[string]any{}
	var secrets []secret
	for _, sec := range f.page.Sections {
		for _, fd := range sec.Fields {
			v := f.values[fd.ID]
			if v == nil || fd.ID == "" {
				continue
			}
			switch fd.Type {
			case "text", "textarea":
				values[fd.ID] = v.text
			case "toggle":
				values[fd.ID] = v.on
			case "select":
				for i, l := range optionLabels(fd.Options) {
					if l == v.text {
						values[fd.ID] = fd.Options[i].Value
						break
					}
				}
			case "secretRef":
				if strings.TrimSpace(v.text) != "" {
					secrets = append(secrets, secret{fd.ID, v.text})
				}
			}
		}
	}
	plan := s.cloudSettings(plugin, id, action, values)
	f.busy, f.status, f.err = true, "", ""
	calls := s.calls()
	go func() {
		var err error
		for _, sc := range secrets {
			var ref string
			if ref, err = s.setPluginSecret(plugin, sc.field, []byte(sc.value)); err != nil {
				break
			}
			values[sc.field] = map[string]string{"ref": ref}
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var stop context.CancelFunc
		if err == nil && plan != nil {
			if plan.remote {
				err = errors.New("请在选择个人模型的设备上发起云会话")
			} else {
				values["device_channel"], stop, err = s.App.StartCloudDevice(ctx, plan.id, plan.choice)
			}
		}
		if err == nil {
			payload, _ := json.Marshal(map[string]any{"values": values})
			err = calls.UIAction(ctx, plugin, id, action, payload)
			if err != nil && stop != nil {
				stop()
			}
		}
		s.post(func() {
			f.busy = false
			if err != nil {
				f.err = describe(err)
				// What the action hid goes back on the page: it did not happen.
				f.gone = nil
				return
			}
			f.dirty = false
			for _, sc := range secrets {
				if v := f.values[sc.field]; v != nil {
					v.text, v.hasRef = "", true
				}
			}
			if action == "submit" {
				f.status = tx("已保存")
			}
		})
	}()
}

// optionLabels are the labels the select shows, made unique (a repeated
// label gets its value appended) so the chosen label maps back to exactly
// one option. A label that still repeats, because a plugin's own label
// already reads "<label>（<value>）" or two options are the same, gets a
// number after it.
func optionLabels(opts []fieldOption) []string {
	count := map[string]int{}
	for _, o := range opts {
		count[o.Label]++
	}
	out := make([]string, len(opts))
	seen := make(map[string]bool, len(opts))
	for i, o := range opts {
		l := o.Label
		if count[o.Label] > 1 {
			l = o.Label + "（" + o.Value + "）"
		}
		base := l
		for n := 2; seen[l]; n++ {
			l = base + "（" + strconv.Itoa(n) + "）"
		}
		seen[l] = true
		out[i] = l
	}
	return out
}
