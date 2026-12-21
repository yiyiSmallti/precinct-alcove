package smartui

import (
	"maps"
	"sort"
)

// RuntimeState holds interactive local state for one rendered Smart Interface
// block. It survives streaming updates: keys the user has already interacted
// with are never overwritten when new tokens arrive.
type RuntimeState struct {
	defaults map[string]any
	values   map[string]any
	dirty    map[string]bool

	// Per-widget ephemeral UI state keyed by node path.
	Tabs        map[string]int
	Accordions  map[string]bool
	Checklist   map[string]bool
	SortCol     map[string]string
	SortDesc    map[string]bool
	TableQuery  map[string]string
	ChartSelect map[string]int
	ShowSource  bool
}

// NewRuntimeState creates an empty interactive state store.
func NewRuntimeState() *RuntimeState {
	return &RuntimeState{
		defaults:    map[string]any{},
		values:      map[string]any{},
		dirty:       map[string]bool{},
		Tabs:        map[string]int{},
		Accordions:  map[string]bool{},
		Checklist:   map[string]bool{},
		SortCol:     map[string]string{},
		SortDesc:    map[string]bool{},
		TableQuery:  map[string]string{},
		ChartSelect: map[string]int{},
	}
}

// Sync merges a newly compiled Document's initial state without clobbering
// keys the user has already modified during or after streaming.
func (r *RuntimeState) Sync(doc *Document) {
	if doc == nil {
		return
	}
	for k, v := range doc.State {
		r.defaults[k] = v
		if !r.dirty[k] {
			r.values[k] = v
		}
	}
}

// Dirty reports whether the user has modified any bound state value.
func (r *RuntimeState) Dirty() bool {
	return len(r.dirty) > 0
}

// Reset restores all bound state values to the Document's defaults.
func (r *RuntimeState) Reset() {
	clear(r.dirty)
	clear(r.values)
	maps.Copy(r.values, r.defaults)
}

// Set updates key to val and marks it as user-modified.
func (r *RuntimeState) Set(key string, val any) {
	if key == "" {
		return
	}
	r.values[key] = val
	r.dirty[key] = true
}

// Float returns a bound float64 value (or fallback if unset).
func (r *RuntimeState) Float(key string, fallback float64) float64 {
	if v, ok := r.values[key]; ok {
		return asFloat(v)
	}
	return fallback
}

// String returns a bound string value (or fallback if unset).
func (r *RuntimeState) String(key string, fallback string) string {
	if v, ok := r.values[key]; ok {
		return formatRaw(v)
	}
	return fallback
}

// Bool returns a bound bool value (or fallback if unset).
func (r *RuntimeState) Bool(key string, fallback bool) bool {
	if v, ok := r.values[key]; ok {
		return asBool(v)
	}
	return fallback
}

// Env computes the full evaluation environment (state + derived computed
// expressions). Computed expressions are evaluated in sorted passes so one
// computed value can depend on another without cycles.
func (r *RuntimeState) Env(doc *Document) map[string]any {
	env := make(map[string]any, len(r.values)+len(doc.Computed))
	maps.Copy(env, r.values)
	if doc == nil || len(doc.Computed) == 0 {
		return env
	}
	keys := make([]string, 0, len(doc.Computed))
	for k := range doc.Computed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// Up to 4 passes resolves chained computed values deterministically.
	passes := min(4, len(keys))
	for pass := 0; pass < passes; pass++ {
		for _, k := range keys {
			if v, err := Eval(doc.Computed[k], env); err == nil {
				env[k] = v
			}
		}
	}
	return env
}

// EvalNumber evaluates an expression or numeric literal in env.
func EvalNumber(expr string, val any, env map[string]any) float64 {
	if expr != "" {
		if v, err := Eval(expr, env); err == nil {
			return asFloat(v)
		}
	}
	return asFloat(val)
}

// EvalDisplay evaluates an item's expr or value and formats it.
func EvalDisplay(expr string, val any, format, unit string, env map[string]any) string {
	var raw any = val
	if expr != "" {
		if v, err := Eval(expr, env); err == nil {
			raw = v
		}
	}
	if s, ok := raw.(string); ok && format == "" {
		s = Interpolate(s, env)
		if unit != "" {
			return s + unit
		}
		return s
	}
	out := FormatValue(raw, format)
	if unit != "" && out != "" {
		return out + unit
	}
	return out
}
