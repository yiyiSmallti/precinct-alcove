// Package catalog reads what the bundled runtime knows about each model:
// its context window and the reasoning efforts dsh accepts for it. The
// facts come from Alcove's own pi-ai provider catalog, with the fixed
// dsh-llm-deepseek facts retained for the official route.
package catalog

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// DefaultContext is the window dsh gives a model no catalog describes
// (dsh-llm-pi-ai and dsh-llm-deepseek's defaultContextWindow).
const DefaultContext = 262144

// Efforts are dsh's reasoning efforts, least thinking first.
var Efforts = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// Model is what the runtime knows about one model of a route.
type Model struct {
	ID string
	// Name is the provider's display name for the model ("GPT-6.1 Sol");
	// "" for a model none names, which the window calls by its ID.
	Name string
	// Context is the window the runtime gives the model unless told
	// otherwise; Max is the largest any bundled catalog states for it (the
	// same model through another service), which a pi-ai route can be told
	// to use instead. Max is Context where no route can be told.
	Context, Max int
	// Efforts the model accepts, in Efforts order; none means it takes no
	// reasoning effort and runs at its provider's default.
	Efforts []string
	// Listed reports whether the route serves the model as it is; an
	// unlisted model of a catalog route must be declared to the runtime.
	Listed bool
}

// Title is how the window names the model: the provider's friendly name,
// or the model's own ID for one none names.
func (m Model) Title() string {
	if m.Name != "" {
		return m.Name
	}
	return m.ID
}

// Catalog reads pi-ai's provider files under Dir on first use.
type Catalog struct {
	// Dir is pi-ai's dist/providers/data directory; "" knows no model.
	Dir string

	mu     sync.Mutex
	routes map[string]map[string]Model
	widest map[string]int   // by bare model id, over every provider file
	byBare map[string]Model // by bare model id, over every provider file
}

// NormalizeEfforts maps provider/gateway effort names (e.g. "none", "ultra")
// into catalog.Efforts order, deduplicated.
func NormalizeEfforts(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	has := map[string]bool{}
	for _, r := range raw {
		switch strings.ToLower(strings.TrimSpace(r)) {
		case "off", "none", "disabled", "disable", "0":
			has["off"] = true
		case "minimal", "min":
			has["minimal"] = true
		case "low":
			has["low"] = true
		case "medium", "med":
			has["medium"] = true
		case "high":
			has["high"] = true
		case "xhigh", "extra_high", "extra-high":
			has["xhigh"] = true
		case "max", "ultra":
			has["max"] = true
		}
	}
	var out []string
	for _, l := range Efforts {
		if has[l] {
			out = append(out, l)
		}
	}
	if len(out) == 1 && out[0] == "off" {
		return nil
	}
	return out
}

// BareID strips any vendor/routing prefix ("auto/deepseek-v4-pro" -> "deepseek-v4-pro").
func BareID(model string) string {
	return model[strings.LastIndex(model, "/")+1:]
}

// FromModules reads Alcove's runtime payload, independently of dsh.
func FromModules(modules string) *Catalog {
	if modules == "" {
		return &Catalog{}
	}
	return &Catalog{Dir: filepath.Join(modules, "@earendil-works", "pi-ai", "dist", "providers", "data")}
}

// The official DeepSeek route is dsh's own adapter, not pi-ai's: it serves
// any model id at these efforts, with a 1M window for the models it lists
// and the SDK profile's defaultContextWindow (1,000,000) for the rest.
const deepseekRoute = "deepseek-official"

var deepseekEfforts = []string{"off", "low", "high", "max"}

// customRoute is a compatible endpoint the user names (credentials.Custom,
// such as a local gateway). No catalog lists it: Index declares its model
// itself, as a reasoning model in the default window with no level map
// (lib/llm.js defaultModelSpec), so it takes the efforts pi-ai gives such
// a model, and the service's model list may state another window.
const customRoute = "custom"

// Lookup returns what the runtime knows of model on route. A model no
// catalog describes comes back with ok false and the default window.
func (c *Catalog) Lookup(route, model string) (m Model, ok bool) {
	if route == deepseekRoute {
		window := 1000000
		if model == "deepseek-flash" || model == "deepseek-v4-pro" {
			window = 1048576
		}
		m := Model{ID: model, Context: window, Max: window, Efforts: deepseekEfforts, Listed: true}
		if c != nil {
			if found, listed := c.bareOf(model); listed {
				m.Name = found.Name
			}
		}
		return m, true
	}
	if route == customRoute {
		if c != nil {
			if found, listed := c.bareOf(model); listed {
				w := found.Context
				if w <= 0 {
					w = DefaultContext
				}
				return Model{ID: model, Name: found.Name, Context: w, Max: max(w, found.Max), Efforts: found.Efforts, Listed: true}, true
			}
		}
		return Model{ID: model, Context: DefaultContext, Max: DefaultContext, Efforts: levels(entry{Reasoning: true}), Listed: true}, true
	}
	m, ok = Model{ID: model, Context: DefaultContext}, false
	if c != nil {
		if found, listed := c.route(route)[model]; listed {
			m, ok = found, true
		} else if found, listed := c.bareOf(model); listed {
			m.Name, m.Efforts = found.Name, found.Efforts
		}
	}
	m.Max = m.Context
	if c.Routes(route) {
		m.Max = max(m.Context, c.widestOf(model))
	}
	return m, ok
}

// indexAll builds widest and byBare across every provider file once.
// Caller must hold c.mu.
func (c *Catalog) indexAll() {
	if c.widest != nil {
		return
	}
	c.widest = map[string]int{}
	c.byBare = map[string]Model{}
	if c.Dir == "" {
		return
	}
	hasMap := map[string]bool{}
	files, _ := filepath.Glob(filepath.Join(c.Dir, "*.json"))
	for _, f := range files {
		var apis map[string]map[string]entry
		if b, err := os.ReadFile(f); err != nil || json.Unmarshal(b, &apis) != nil {
			continue
		}
		for _, models := range apis {
			for _, e := range models {
				if e.ID == "" || (e.Type != "" && e.Type != "chat") {
					continue
				}
				id := BareID(e.ID)
				c.widest[id] = max(c.widest[id], e.ContextWindow)
				cur, exists := c.byBare[id]
				explicit := len(e.LevelMap) > 0
				// Prefer entries that explicitly specify thinkingLevelMap over generic fallbacks.
				if !exists || (explicit && !hasMap[id]) {
					c.byBare[id] = Model{ID: id, Name: e.Name, Context: e.ContextWindow, Max: c.widest[id], Efforts: levels(e), Listed: true}
					hasMap[id] = explicit
				} else if cur.Max < c.widest[id] {
					cur.Max = c.widest[id]
					c.byBare[id] = cur
				}
			}
		}
	}
	for id, m := range c.byBare {
		m.Max = max(m.Context, c.widest[id])
		c.byBare[id] = m
	}
}

// bareOf looks up model by its bare id across every provider file.
func (c *Catalog) bareOf(model string) (Model, bool) {
	if c == nil || c.Dir == "" {
		return Model{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.indexAll()
	m, ok := c.byBare[BareID(model)]
	return m, ok
}

// NameOf is the friendly name any provider file gives model, "" for one
// none lists (the window then calls it by its ID).
func (c *Catalog) NameOf(model string) string {
	m, _ := c.bareOf(model)
	return m.Name
}

// widestOf is the largest window any provider file states for model, by
// its bare id (openrouter's "openai/gpt-6.1-sol" is "gpt-6.1-sol"); 0 for
// a model none lists.
func (c *Catalog) widestOf(model string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.indexAll()
	return c.widest[BareID(model)]
}

// Routes reports whether route is one the catalog describes, so an
// unlisted model of it has to be declared.
func (c *Catalog) Routes(route string) bool {
	return c != nil && len(c.route(route)) > 0
}

// ModelIDs lists the bundled chat models for a provider without querying an API.
func (c *Catalog) ModelIDs(route string) []string {
	if c == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(c.route(route)))
}

func (c *Catalog) route(route string) map[string]Model {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := c.routes[route]; ok {
		return m
	}
	if c.routes == nil {
		c.routes = map[string]map[string]Model{}
	}
	m := c.read(route)
	c.routes[route] = m
	return m
}

// entry is one model of a pi-ai provider file.
type entry struct {
	ID            string             `json:"id"`
	Name          string             `json:"name"`
	Type          string             `json:"type"`
	Reasoning     bool               `json:"reasoning"`
	ContextWindow int                `json:"contextWindow"`
	LevelMap      map[string]*string `json:"thinkingLevelMap"`
}

// read loads route's file: {api: {"kind:id": entry}}. A missing or broken
// file knows no model; the runtime then reports the model itself.
func (c *Catalog) read(route string) map[string]Model {
	out := map[string]Model{}
	if c.Dir == "" || route == "" || strings.ContainsAny(route, `/\.`) {
		return out
	}
	b, err := os.ReadFile(filepath.Join(c.Dir, route+".json"))
	if err != nil {
		return out
	}
	var apis map[string]map[string]entry
	if json.Unmarshal(b, &apis) != nil {
		return out
	}
	for _, models := range apis {
		for _, e := range models {
			if e.ID == "" || (e.Type != "" && e.Type != "chat") {
				continue
			}
			out[e.ID] = Model{ID: e.ID, Name: e.Name, Context: e.ContextWindow, Efforts: levels(e), Listed: true}
		}
	}
	return out
}

// levels are the efforts dsh-llm-pi-ai offers for e
// (getSupportedThinkingLevels): none for a model without reasoning; a level
// mapped to null is unsupported, and xhigh and max must be mapped to exist.
// A model offering only "off" offers nothing (dsh then omits the control).
func levels(e entry) []string {
	if !e.Reasoning {
		return nil
	}
	var out []string
	for _, l := range Efforts {
		wire, set := e.LevelMap[l]
		if set && wire == nil {
			continue
		}
		if (l == "xhigh" || l == "max") && !set {
			continue
		}
		out = append(out, l)
	}
	if len(out) == 1 && out[0] == "off" {
		return nil
	}
	return out
}

// Supports reports whether m accepts effort.
func (m Model) Supports(effort string) bool {
	for _, e := range m.Efforts {
		if e == effort {
			return true
		}
	}
	return false
}
