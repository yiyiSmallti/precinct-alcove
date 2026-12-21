// Package smartui compiles and evaluates declarative, reactive Smart Interface
// (智能界面) specifications embedded in Markdown replies.
//
// Inspired by GPT-6's Intelligent UI architecture, a specification interleaves
// layout primitives, native data visualizations, and stateful interactive
// controls. During streaming, incomplete JSON is auto-closed so interfaces
// materialize progressively while preserving any local state the user has
// already interacted with.
package smartui

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	maxNodeDepth = 16
	maxNodeCount = 500
	maxExprLen   = 512
)

// Document is a compiled Smart Interface block.
type Document struct {
	Title       string            `json:"title,omitempty"`
	Subtitle    string            `json:"subtitle,omitempty"`
	Description string            `json:"description,omitempty"`
	State       map[string]any    `json:"state,omitempty"`
	Computed    map[string]string `json:"computed,omitempty"`
	Children    []Node            `json:"children,omitempty"`
	Body        []Node            `json:"body,omitempty"`
	// Streaming is true when compiled from an unclosed streaming fence.
	Streaming bool `json:"-"`
}

// Nodes returns the document's top-level component list.
func (d *Document) Nodes() []Node {
	if len(d.Children) > 0 {
		return d.Children
	}
	return d.Body
}

// Node is one component in a Smart Interface tree.
type Node struct {
	Type        string `json:"type"`
	ID          string `json:"id,omitempty"`
	Title       string `json:"title,omitempty"`
	Subtitle    string `json:"subtitle,omitempty"`
	Label       string `json:"label,omitempty"`
	Text        string `json:"text,omitempty"`
	Help        string `json:"help,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Tone        string `json:"tone,omitempty"`
	Style       string `json:"style,omitempty"`
	Unit        string `json:"unit,omitempty"`
	Format      string `json:"format,omitempty"`

	// Typography / layout options.
	Level     int  `json:"level,omitempty"`
	Columns   int  `json:"columns,omitempty"`
	Gap       int  `json:"gap,omitempty"`
	Wrap      bool `json:"wrap,omitempty"`
	Muted     bool `json:"muted,omitempty"`
	Mono      bool `json:"mono,omitempty"`
	Bold      bool `json:"bold,omitempty"`
	Multiline bool `json:"multiline,omitempty"`
	Open      bool `json:"open,omitempty"`

	// Reactive state binding & expression fields.
	Bind   string         `json:"bind,omitempty"`
	Expr   string         `json:"expr,omitempty"`
	Value  any            `json:"value,omitempty"`
	Min    *float64       `json:"min,omitempty"`
	Max    *float64       `json:"max,omitempty"`
	Step   *float64       `json:"step,omitempty"`
	Set    map[string]any `json:"set,omitempty"`
	Reset  bool           `json:"reset,omitempty"`
	Prompt string         `json:"prompt,omitempty"`

	// Container / composite children.
	Children []Node    `json:"children,omitempty"`
	Tabs     []TabPane `json:"tabs,omitempty"`

	// Options for select / segmented controls.
	Options []Option `json:"options,omitempty"`

	// Data visualization fields (chart, metrics, table, timeline, checklist, chips).
	Kind       string           `json:"kind,omitempty"` // bar | hbar | line | area | pie | donut
	Height     float32          `json:"height,omitempty"`
	Stacked    bool             `json:"stacked,omitempty"`
	Labels     []string         `json:"labels,omitempty"`
	Series     []ChartSeries    `json:"series,omitempty"`
	Items      []DataItem       `json:"items,omitempty"`
	TableCols  []TableColumn    `json:"tableColumns,omitempty"`
	TableRows  []map[string]any `json:"rows,omitempty"`
	Sortable   bool             `json:"sortable,omitempty"`
	Searchable bool             `json:"searchable,omitempty"`
	Chips      []Chip           `json:"chips,omitempty"`

	// RawColumns allows "columns" to be either an int (for grid) or a
	// []TableColumn (for table), decoded in UnmarshalJSON.
	rawColumns json.RawMessage
}

// TabPane is one tab of a "tabs" component.
type TabPane struct {
	Label    string `json:"label"`
	Children []Node `json:"children,omitempty"`
}

// Option is a choice in a select or segmented control.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// UnmarshalJSON accepts either "value" or {"value": ..., "label": ...}.
func (o *Option) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		o.Value, o.Label = s, s
		return nil
	}
	var obj struct {
		Value string `json:"value"`
		Label string `json:"label"`
	}
	if err := json.Unmarshal(b, &obj); err != nil {
		return err
	}
	if obj.Label == "" {
		obj.Label = obj.Value
	}
	o.Value, o.Label = obj.Value, obj.Label
	return nil
}

// ChartSeries is one data series in a multi-series chart.
type ChartSeries struct {
	Name   string    `json:"name"`
	Values []float64 `json:"values,omitempty"`
	Exprs  []string  `json:"exprs,omitempty"`
	Tone   string    `json:"tone,omitempty"`
}

// DataItem is a structured item used by metrics, single-series charts,
// timelines, checklists, and chips.
type DataItem struct {
	ID      string   `json:"id,omitempty"`
	Label   string   `json:"label,omitempty"`
	Title   string   `json:"title,omitempty"`
	Value   any      `json:"value,omitempty"`
	Expr    string   `json:"expr,omitempty"`
	Unit    string   `json:"unit,omitempty"`
	Format  string   `json:"format,omitempty"`
	Delta   string   `json:"delta,omitempty"`
	Time    string   `json:"time,omitempty"`
	Text    string   `json:"text,omitempty"`
	Note    string   `json:"note,omitempty"`
	Tone    string   `json:"tone,omitempty"`
	Checked bool     `json:"checked,omitempty"`
	Chips   []Chip   `json:"chips,omitempty"`
	Values  []string `json:"values,omitempty"`
}

// Chip is a short status or category badge.
type Chip struct {
	Label string `json:"label"`
	Tone  string `json:"tone,omitempty"`
}

// TableColumn defines one column of a table component.
type TableColumn struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Align  string `json:"align,omitempty"` // left | center | right
	Format string `json:"format,omitempty"`
}

// UnmarshalJSON decodes Node while letting "columns" be either an integer
// (for grid) or an array of TableColumn (for table).
func (n *Node) UnmarshalJSON(b []byte) error {
	type alias Node
	aux := struct {
		*alias
		Columns json.RawMessage `json:"columns,omitempty"`
	}{alias: (*alias)(n)}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	if len(aux.Columns) > 0 {
		var colInt int
		if json.Unmarshal(aux.Columns, &colInt) == nil {
			n.Columns = colInt
		} else {
			var cols []TableColumn
			if json.Unmarshal(aux.Columns, &cols) == nil {
				n.TableCols = cols
			} else {
				var names []string
				if json.Unmarshal(aux.Columns, &names) == nil {
					for _, name := range names {
						n.TableCols = append(n.TableCols, TableColumn{Key: name, Label: name})
					}
				}
			}
		}
	}
	return nil
}

// Compile parses a Smart Interface JSON specification. When streaming is true,
// incomplete JSON is auto-closed so partial trees can render progressively.
func Compile(src string, streaming bool) (*Document, error) {
	trimmed := strings.TrimSpace(src)
	if trimmed == "" {
		return nil, errors.New("empty smartui specification")
	}
	raw := trimmed
	if streaming {
		raw = repairPartialJSON(trimmed)
	}
	// First check if the root object is a Document or a single Node (has "type").
	var probe struct {
		Type     string          `json:"type"`
		Children json.RawMessage `json:"children"`
		Body     json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &probe); err != nil {
		return nil, err
	}
	var doc Document
	if probe.Type != "" {
		var node Node
		if err := json.Unmarshal([]byte(raw), &node); err != nil {
			return nil, err
		}
		// Lift state/computed if present alongside a root node.
		var meta struct {
			Title       string            `json:"title"`
			Subtitle    string            `json:"subtitle"`
			Description string            `json:"description"`
			State       map[string]any    `json:"state"`
			Computed    map[string]string `json:"computed"`
		}
		_ = json.Unmarshal([]byte(raw), &meta)
		doc = Document{
			Title:       meta.Title,
			Subtitle:    meta.Subtitle,
			Description: meta.Description,
			State:       meta.State,
			Computed:    meta.Computed,
			Children:    []Node{node},
		}
		// Avoid duplicating the card title if the single node already carries it.
		if node.Type == "chart" || node.Type == "table" || node.Type == "card" || node.Type == "timeline" || node.Type == "checklist" {
			doc.Title = ""
			doc.Subtitle = ""
			doc.Description = ""
		}
	} else {
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			return nil, err
		}
	}
	doc.Streaming = streaming
	if err := validateDocument(&doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

// CompileChart parses a ```chart shorthand block directly into a Document
// containing a single chart Node.
func CompileChart(src string, streaming bool) (*Document, error) {
	trimmed := strings.TrimSpace(src)
	if trimmed == "" {
		return nil, errors.New("empty chart specification")
	}
	raw := trimmed
	if streaming {
		raw = repairPartialJSON(trimmed)
	}
	var node Node
	if err := json.Unmarshal([]byte(raw), &node); err != nil {
		return nil, err
	}
	// Allow "type": "bar" / "line" / "pie" etc. as shorthand for "kind".
	if node.Kind == "" && node.Type != "" && node.Type != "chart" {
		node.Kind = node.Type
	}
	if node.Kind == "" {
		node.Kind = "bar"
	}
	node.Type = "chart"
	doc := &Document{
		Children:  []Node{node},
		Streaming: streaming,
	}
	if err := validateDocument(doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func validateDocument(doc *Document) error {
	for k, expr := range doc.Computed {
		if len(expr) > maxExprLen {
			return fmt.Errorf("computed expression %q exceeds limit", k)
		}
	}
	count := 0
	var walk func(nodes []Node, depth int) error
	walk = func(nodes []Node, depth int) error {
		if depth > maxNodeDepth {
			return errors.New("smartui component tree too deep")
		}
		for i := range nodes {
			count++
			if count > maxNodeCount {
				return errors.New("smartui component tree too large")
			}
			n := &nodes[i]
			if len(n.Expr) > maxExprLen {
				return errors.New("smartui expression too long")
			}
			if err := walk(n.Children, depth+1); err != nil {
				return err
			}
			for j := range n.Tabs {
				if err := walk(n.Tabs[j].Children, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(doc.Nodes(), 0); err != nil {
		return err
	}
	if count == 0 && doc.Title == "" && !doc.Streaming {
		return errors.New("smartui document has no components")
	}
	return nil
}
