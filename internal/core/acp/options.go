package acp

import (
	"context"
	"errors"
	"slices"
	"strings"
)

type Choice struct {
	ID, ModelID, Value, Name string
	Options                  []Choice
}
type ConfigOption struct {
	ID, Category, Name, Type string
	CurrentValue             any
	Options                  []Choice
}
type Options struct {
	Modes struct {
		CurrentModeID  string
		AvailableModes []Choice
	}
	Models struct {
		CurrentModelID  string
		AvailableModels []Choice
	}
	ConfigOptions []ConfigOption
}
type Selector struct {
	Kind, ConfigID, Current string
	Choices                 []Choice
}

func (o Options) Selectors() []Selector {
	var out []Selector
	for _, kind := range []string{"mode", "model"} {
		sel := Selector{Kind: kind}
		for _, opt := range o.ConfigOptions {
			if opt.Category != kind && strings.ToLower(opt.ID) != kind {
				continue
			}
			sel = opt.selector(kind)
			break
		}
		if len(sel.Choices) == 0 {
			sel.ConfigID = ""
			if kind == "mode" {
				sel.Current, sel.Choices = o.Modes.CurrentModeID, o.Modes.AvailableModes
			} else {
				sel.Current, sel.Choices = o.Models.CurrentModelID, o.Models.AvailableModels
			}
		}
		if len(sel.Choices) > 0 {
			out = append(out, sel)
		}
	}
	return out
}

// selector is the one that holds option id, or the session's mode for "".
func (o Options) selector(id string) (Selector, bool) {
	if id == "" {
		for _, sel := range o.Selectors() {
			if sel.Kind == "mode" {
				return sel, true
			}
		}
		return Selector{}, false
	}
	for _, opt := range o.ConfigOptions {
		if opt.ID == id {
			return opt.selector(""), true
		}
	}
	return Selector{}, false
}

func (opt ConfigOption) selector(kind string) Selector {
	sel := Selector{Kind: kind, ConfigID: opt.ID}
	sel.Current, _ = opt.CurrentValue.(string)
	for _, ch := range opt.Options {
		if len(ch.Options) > 0 {
			sel.Choices = append(sel.Choices, ch.Options...)
		} else {
			sel.Choices = append(sel.Choices, ch)
		}
	}
	return sel
}

func (s Selector) offers(key string) bool {
	return slices.ContainsFunc(s.Choices, func(ch Choice) bool { return ch.Key() == key })
}

// set records option id's value, for an agent that answers a change
// without its options.
func (o *Options) set(id, value string) {
	list := slices.Clone(o.ConfigOptions)
	for i := range list {
		if list[i].ID == id {
			list[i].CurrentValue = value
		}
	}
	o.ConfigOptions = list
}

func (ch Choice) Key() string {
	if ch.Value != "" {
		return ch.Value
	}
	if ch.ModelID != "" {
		return ch.ModelID
	}
	return ch.ID
}
func (ch Choice) Label() string {
	if ch.Name != "" {
		return ch.Name
	}
	return ch.Key()
}
func (o *Options) Apply(u Update) {
	if u.ConfigOptions != nil {
		o.ConfigOptions = u.ConfigOptions
	}
	if u.CurrentModeID != "" {
		o.Modes.CurrentModeID = u.CurrentModeID
	}
	if u.CurrentModelID != "" {
		o.Models.CurrentModelID = u.CurrentModelID
	}
}
func (c *Client) Select(ctx context.Context, sel Selector, id string) (Update, error) {
	var u Update
	params := object{"sessionId": c.id}
	method := "session/set_" + sel.Kind
	switch {
	case sel.ConfigID != "":
		method = "session/set_config_option"
		params["configId"], params["value"] = sel.ConfigID, id
	case sel.Kind == "model":
		params["modelId"] = id
		u.CurrentModelID = id
	case sel.Kind == "mode":
		params["modeId"] = id
		u.CurrentModeID = id
	default:
		return u, errors.New("不支持此选项")
	}
	err := c.rpc.Call(ctx, method, params, &u)
	return u, err
}
