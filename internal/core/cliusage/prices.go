package cliusage

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"regexp"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// Rates are USD per million tokens. Input excludes cache hits and writes.
type Rates struct{ Input, Output, Read, Write, Hour float64 }
type Prices map[string]Rates

var suffix = regexp.MustCompile(`(-[0-9]{4}-[0-9]{2}-[0-9]{2}|-[0-9]{8}|-(minimal|low|medium|high|xhigh|auto|none))$`)

func (p Prices) Lookup(model string, context int64) (Rates, bool) {
	model = strings.ToLower(strings.TrimSpace(model))
	if r, ok := p[model]; ok {
		return r, true
	}
	model = suffix.ReplaceAllString(model, "")
	if r, ok := p[model]; ok {
		return r, true
	}
	switch model {
	case "claude-haiku-5-5":
		if context > 100000 {
			return Rates{0.5, 2.5, 0.05, 0.625, 1}, true
		}
		return Rates{0.1, 0.5, 0.01, 0.125, 0.2}, true
	case "claude-haiku-4-5":
		return Rates{1, 5, 0.1, 1.25, 2}, true
	case "claude-sonnet-4", "claude-sonnet-4-5":
		if context > 200000 {
			return Rates{6, 22.5, 0.6, 7.5, 12}, true
		}
		fallthrough
	case "claude-sonnet-4-6", "claude-sonnet-3-7", "claude-sonnet-3-5":
		return Rates{3, 15, 0.3, 3.75, 6}, true
	case "claude-sonnet-5":
		return Rates{2, 10, 0.2, 2.5, 4}, true
	case "claude-sonnet-5-5":
		return Rates{2, 10, 0.1, 2.5, 4}, true
	case "claude-opus-4", "claude-opus-4-1":
		return Rates{15, 75, 1.5, 18.75, 30}, true
	case "claude-opus-4-5", "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-opus-5":
		return Rates{5, 25, 0.5, 6.25, 10}, true
	case "claude-opus-5-5":
		return Rates{4, 20, 0.2, 5, 8}, true
	case "claude-fable-5-2", "claude-mythos-5-2":
		return Rates{8, 40, 0.2, 10, 16}, true
	case "claude-fable-5-1", "claude-mythos-5-1":
		return Rates{10, 50, 0.25, 12.5, 20}, true
	case "claude-fable-5", "claude-mythos-5":
		return Rates{10, 50, 1, 12.5, 20}, true
	}
	var r Rates
	switch model {
	case "gpt-5", "gpt-5.1", "gpt-5.1-codex", "gpt-5.1-codex-max":
		return Rates{1.25, 10, 0.125, 0, 0}, true
	case "gpt-5.1-codex-mini":
		return Rates{0.25, 2, 0.025, 0, 0}, true
	case "gpt-5.2", "gpt-5.2-codex", "gpt-5.3", "gpt-5.3-codex", "gpt-5.3-codex-spark":
		return Rates{1.75, 14, 0.175, 0, 0}, true
	case "gpt-5.2-pro":
		return Rates{21, 168, 21, 0, 0}, true
	case "gpt-5.4-mini":
		return Rates{0.75, 4.5, 0.075, 0, 0}, true
	case "gpt-5.4-nano":
		return Rates{0.2, 1.25, 0.02, 0, 0}, true
	case "gpt-5.4-pro", "gpt-5.5-pro":
		r = Rates{30, 180, 30, 0, 0}
	case "gpt-5.4":
		r = Rates{2.5, 15, 0.25, 0, 0}
	case "gpt-5.5":
		r = Rates{5, 30, 0.5, 0, 0}
	case "gpt-5.6-sol":
		r = Rates{4, 20, 0.4, 0, 0}
	case "gpt-5.6-terra":
		r = Rates{2, 12, 0.2, 0, 0}
	case "gpt-5.6-luna":
		r = Rates{0.2, 1.2, 0.02, 0, 0}
	case "gpt-6-astra":
		r = Rates{10, 50, 1, 0, 0}
	case "gpt-6-sol":
		r = Rates{2, 10, 0.2, 0, 0}
	case "gpt-6.1-sol", "gpt-6.2-sol":
		r = Rates{2, 10, 0.1, 0, 0}
	case "gpt-6.1-terra":
		r = Rates{1, 5, 0.05, 0, 0}
	case "gpt-6.2-astra", "gpt-6.3-astra":
		r = Rates{8, 40, 0.4, 0, 0}
	case "gpt-6-luna":
		r = Rates{0.1, 0.5, 0.01, 0, 0}
	default:
		return Rates{}, false
	}
	if context > 272000 {
		r.Input *= 2
		r.Read *= 2
		r.Output *= 1.5
	}
	return r, true
}

func ReadPrices(path string) (Prices, error) {
	p := Prices{}
	err := fsutil.ReadJSON(path, &p)
	return p, err
}

func SetPrice(path, model string, r Rates) error {
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return errors.New("请填写模型 ID")
	}
	for _, v := range []float64{r.Input, r.Output, r.Read, r.Write, r.Hour} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return errors.New("单价必须是非负数字")
		}
	}
	raw := map[string]map[string]json.RawMessage{}
	b, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(b, &raw); err != nil || raw == nil {
			return errors.New("价格表格式错误")
		}
		if err = fsutil.WriteFile(path+".bak", b, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if raw[model] == nil {
		raw[model] = map[string]json.RawMessage{}
	}
	for key, val := range map[string]float64{"Input": r.Input, "Output": r.Output, "Read": r.Read, "Write": r.Write, "Hour": r.Hour} {
		raw[model][key], _ = json.Marshal(val)
	}
	return fsutil.WriteJSON(path, raw, 0600)
}
