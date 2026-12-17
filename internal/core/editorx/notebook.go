package editorx

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
)

const (
	// MaxNotebookBytes is the largest notebook Alcove opens as cells.
	MaxNotebookBytes = 16 << 20
	// What one run of a cell keeps of its output.
	maxCellStream  = 2 << 20
	maxCellOutput  = 16 << 20
	maxCellOutputs = 2000
)

// Notebook is a Jupyter notebook. What Alcove does not edit (metadata,
// attachments, outputs of kinds it does not show, fields it does not know)
// is kept as the file has it, in the file's order.
type Notebook struct {
	Cells  []*NotebookCell
	fields jsonObject
	indent string
	minor  int
}

// NotebookCell is one cell.
type NotebookCell struct {
	Key     int // one no other cell has, of any notebook read before either
	Type    string
	Source  string
	Count   int // execution_count, 0 when it has not run
	Outputs []NotebookOutput
	// Clipped says the last run printed more than Alcove keeps.
	Clipped bool
	// Run counts the times the outputs began anew, and Changed the changes
	// of them since, for views to keep what they made of the others.
	Run, Changed int

	fields     jsonObject
	source     string // Source, Type, Count as the fields have them
	kind       string
	count      int
	newOutputs bool
	size       int
}

// NotebookOutput is one output of a code cell.
type NotebookOutput struct {
	Type string // stream, display_data, execute_result, error
	Name string // stdout or stderr
	Text string // a stream's text
	raw  json.RawMessage
	data map[string]json.RawMessage
}

type jsonField struct {
	key string
	raw json.RawMessage
}

// jsonObject is a JSON object with its fields in order.
type jsonObject []jsonField

func (o *jsonObject) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	if t, err := d.Token(); err != nil {
		return err
	} else if t != json.Delim('{') {
		return errors.New("不是 JSON 对象")
	}
	*o = nil
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		f := jsonField{key: t.(string)}
		if err := d.Decode(&f.raw); err != nil {
			return err
		}
		*o = append(*o, f)
	}
	_, err := d.Token()
	return err
}

func (o jsonObject) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(rawJSON(f.key))
		b.WriteByte(':')
		b.Write(f.raw)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (o jsonObject) get(key string) json.RawMessage {
	for _, f := range o {
		if f.key == key {
			return f.raw
		}
	}
	return nil
}

func (o jsonObject) with(key string, v any) jsonObject {
	raw := rawJSON(v)
	for i, f := range o {
		if f.key == key {
			o = slices.Clone(o)
			o[i].raw = raw
			return o
		}
	}
	return append(slices.Clip(o), jsonField{key, raw})
}

func (o jsonObject) without(keys ...string) jsonObject {
	return slices.DeleteFunc(slices.Clone(o), func(f jsonField) bool { return slices.Contains(keys, f.key) })
}

// rawJSON is v as JSON, with < and & as themselves as Jupyter writes them.
func rawJSON(v any) json.RawMessage {
	if o, ok := v.(jsonObject); ok {
		b, _ := o.MarshalJSON()
		return b
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return json.RawMessage("null")
	}
	return bytes.TrimSpace(b.Bytes())
}

// nbText reads a string, or the lines of one.
func nbText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var lines []string
	if json.Unmarshal(raw, &lines) == nil {
		return strings.Join(lines, "")
	}
	return ""
}

func nbLines(s string) []string {
	if s == "" {
		return []string{}
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// ParseNotebook reads a notebook of format 4. An empty file is a new one.
func ParseNotebook(text string) (*Notebook, error) {
	text = strings.TrimPrefix(text, "\uFEFF")
	if strings.TrimSpace(text) == "" {
		text = `{"cells": [], "metadata": {}, "nbformat": 4, "nbformat_minor": 5}`
	}
	if len(text) > MaxNotebookBytes {
		return nil, fmt.Errorf("笔记本超过 %d MiB", MaxNotebookBytes>>20)
	}
	nb := &Notebook{indent: " "}
	if _, rest, ok := strings.Cut(text, "\n"); ok {
		if n := len(rest) - len(strings.TrimLeft(rest, " \t")); n > 0 && n <= 8 {
			nb.indent = rest[:n]
		}
	}
	if err := json.Unmarshal([]byte(text), &nb.fields); err != nil {
		return nil, fmt.Errorf("不是有效的笔记本：%w", err)
	}
	major := 0
	_ = json.Unmarshal(nb.fields.get("nbformat"), &major)
	_ = json.Unmarshal(nb.fields.get("nbformat_minor"), &nb.minor)
	if major != 4 {
		return nil, fmt.Errorf("只支持第 4 版格式的笔记本（这份是第 %d 版）", major)
	}
	var cells []jsonObject
	if raw := nb.fields.get("cells"); raw == nil || json.Unmarshal(raw, &cells) != nil {
		return nil, errors.New("笔记本里没有单元列表")
	}
	for _, f := range cells {
		c := &NotebookCell{Key: newCellKey(), fields: f, Source: nbText(f.get("source"))}
		_ = json.Unmarshal(f.get("cell_type"), &c.Type)
		_ = json.Unmarshal(f.get("execution_count"), &c.Count)
		var outs []json.RawMessage
		_ = json.Unmarshal(f.get("outputs"), &outs)
		for _, raw := range outs {
			c.Outputs = append(c.Outputs, parseOutput(raw))
		}
		c.source, c.kind, c.count = c.Source, c.Type, c.Count
		nb.Cells = append(nb.Cells, c)
	}
	if len(nb.Cells) == 0 {
		nb.Insert(0, "code")
	}
	return nb, nil
}

var cellKeys atomic.Int64

// newCellKey is a key not given before. A notebook read again has new ones,
// so that what a Python still sends for the cells it ran goes to none of
// them.
func newCellKey() int { return int(cellKeys.Add(1)) }

func parseOutput(raw json.RawMessage) NotebookOutput {
	var v struct {
		Type string                     `json:"output_type"`
		Name string                     `json:"name"`
		Text json.RawMessage            `json:"text"`
		Data map[string]json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(raw, &v)
	return NotebookOutput{Type: v.Type, Name: v.Name, Text: nbText(v.Text), raw: raw, data: v.Data}
}

// Clone is a copy to write while the notebook goes on being edited.
func (nb *Notebook) Clone() *Notebook {
	c := *nb
	c.Cells = make([]*NotebookCell, len(nb.Cells))
	for i, cell := range nb.Cells {
		v := *cell
		v.Outputs = slices.Clone(cell.Outputs)
		c.Cells[i] = &v
	}
	return &c
}

// Text is the notebook as its file.
func (nb *Notebook) Text() string {
	cells := make([]json.RawMessage, len(nb.Cells))
	for i, c := range nb.Cells {
		cells[i] = rawJSON(c.object())
	}
	raw := rawJSON(nb.fields.with("cells", cells))
	var b bytes.Buffer
	if json.Indent(&b, raw, "", nb.indent) != nil {
		return string(raw) + "\n"
	}
	return b.String() + "\n"
}

func (c *NotebookCell) object() jsonObject {
	f := c.fields
	if c.Type != c.kind {
		f = f.with("cell_type", c.Type)
		if c.Type != "code" {
			f = f.without("outputs", "execution_count")
		}
	}
	if c.Source != c.source || f.get("source") == nil {
		f = f.with("source", nbLines(c.Source))
	}
	if c.Type != "code" {
		return f
	}
	if c.Count != c.count || f.get("execution_count") == nil {
		if c.Count > 0 {
			f = f.with("execution_count", c.Count)
		} else {
			f = f.with("execution_count", nil)
		}
	}
	if c.newOutputs || f.get("outputs") == nil {
		outs := make([]json.RawMessage, len(c.Outputs))
		for i, o := range c.Outputs {
			outs[i] = o.raw
			if o.raw == nil {
				outs[i] = rawJSON(jsonObject{
					{"name", rawJSON(o.Name)}, {"output_type", rawJSON("stream")}, {"text", rawJSON(nbLines(o.Text))},
				})
			}
		}
		f = f.with("outputs", outs)
	}
	return f
}

// Index is where the cell with key is, -1 when it is gone.
func (nb *Notebook) Index(key int) int {
	return slices.IndexFunc(nb.Cells, func(c *NotebookCell) bool { return c.Key == key })
}

// Insert puts an empty cell at at.
func (nb *Notebook) Insert(at int, kind string) *NotebookCell {
	f := jsonObject{{"cell_type", rawJSON(kind)}}
	// Formats before 4.5 have no ids, and Jupyter rejects files that mix.
	if nb.minor >= 5 {
		var id [4]byte
		_, _ = rand.Read(id[:])
		f = append(f, jsonField{"id", rawJSON(hex.EncodeToString(id[:]))})
	}
	f = append(f, jsonField{"metadata", json.RawMessage("{}")})
	c := &NotebookCell{Key: newCellKey(), Type: kind, kind: kind, fields: f}
	nb.Cells = slices.Insert(nb.Cells, max(0, min(at, len(nb.Cells))), c)
	return c
}

// Delete takes a cell out, and returns it to put back. A notebook keeps at
// least one cell.
func (nb *Notebook) Delete(at int) *NotebookCell {
	if at < 0 || at >= len(nb.Cells) {
		return nil
	}
	c := nb.Cells[at]
	nb.Cells = slices.Delete(nb.Cells, at, at+1)
	if len(nb.Cells) == 0 {
		nb.Insert(0, "code")
	}
	return c
}

// Restore puts a deleted cell back.
func (nb *Notebook) Restore(at int, c *NotebookCell) {
	nb.Cells = slices.Insert(nb.Cells, max(0, min(at, len(nb.Cells))), c)
}

// Move moves the cell at from by delta places.
func (nb *Notebook) Move(from, delta int) bool {
	to := from + delta
	if from < 0 || from >= len(nb.Cells) || to < 0 || to >= len(nb.Cells) {
		return false
	}
	c := nb.Cells[from]
	nb.Cells = slices.Insert(slices.Delete(nb.Cells, from, from+1), to, c)
	return true
}

// SetType makes a cell code, markdown or raw; only code keeps outputs.
func (c *NotebookCell) SetType(kind string) {
	if c.Type == kind {
		return
	}
	c.Type = kind
	c.ClearOutputs()
}

// ClearOutputs forgets what the cell printed, as before a run.
func (c *NotebookCell) ClearOutputs() {
	c.Outputs, c.Count, c.size, c.Clipped = nil, 0, 0, false
	c.newOutputs = true
	c.Run, c.Changed = c.Run+1, 0
}

// AddStream adds printed text.
func (c *NotebookCell) AddStream(name, text string) {
	c.Changed++
	n := 0
	for _, o := range c.Outputs {
		if o.raw == nil {
			n += len(o.Text)
		}
	}
	if n+len(text) > maxCellStream {
		c.Clipped = true
		text = strings.ToValidUTF8(text[:max(0, maxCellStream-n)], "")
	}
	if text == "" {
		return
	}
	if i := len(c.Outputs) - 1; i >= 0 && c.Outputs[i].raw == nil && c.Outputs[i].Name == name {
		c.Outputs[i].Text += text
	} else if len(c.Outputs) < maxCellOutputs {
		c.Outputs = append(c.Outputs, NotebookOutput{Type: "stream", Name: name, Text: text})
	} else {
		c.Clipped = true
	}
	c.newOutputs = true
}

// AddOutput adds an output in the file's form.
func (c *NotebookCell) AddOutput(raw json.RawMessage) {
	c.Changed++
	if c.size += len(raw); c.size > maxCellOutput || len(c.Outputs) >= maxCellOutputs {
		c.Clipped = true
		return
	}
	c.Outputs = append(c.Outputs, parseOutput(raw))
	c.newOutputs = true
}

// Image is an output's picture and its type, nil when it has none. SVG is
// returned as SVG does.
func (o NotebookOutput) Image() ([]byte, string) {
	for _, mime := range []string{"image/png", "image/jpeg", "image/gif", "image/webp"} {
		if raw := o.data[mime]; raw != nil {
			b64 := strings.Map(func(r rune) rune {
				if r == '\n' || r == '\r' || r == ' ' {
					return -1
				}
				return r
			}, nbText(raw))
			if b, err := base64.StdEncoding.DecodeString(b64); err == nil && len(b) > 0 {
				return b, mime
			}
		}
	}
	return nil, ""
}

// SVG is an output's drawing, "" when it has none.
func (o NotebookOutput) SVG() string { return nbText(o.data["image/svg+xml"]) }

// HTML is an output's page, "" when it has none. It is anyone's: show it only
// where its scripts cannot run.
func (o NotebookOutput) HTML() string { return nbText(o.data["text/html"]) }

// Markdown is an output's Markdown, "" when it has none.
func (o NotebookOutput) Markdown() string { return nbText(o.data["text/markdown"]) }

// Plain is an output as text: what it printed, its plain form, or its error.
func (o NotebookOutput) Plain() string {
	switch o.Type {
	case "stream":
		return TerminalText(o.Text)
	case "error":
		var e struct {
			Name  string   `json:"ename"`
			Value string   `json:"evalue"`
			Trace []string `json:"traceback"`
		}
		_ = json.Unmarshal(o.raw, &e)
		if len(e.Trace) > 0 {
			return TerminalText(strings.Join(e.Trace, "\n"))
		}
		return e.Name + "：" + e.Value
	}
	if raw := o.data["text/plain"]; raw != nil {
		return TerminalText(nbText(raw))
	}
	for mime, raw := range o.data {
		if strings.HasSuffix(mime, "json") {
			return string(raw)
		}
	}
	return ""
}

var ansiCodes = regexp.MustCompile("\x1b(\\[[0-9;?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)|[@-Z\\\\-_])")

// TerminalText is text as a terminal would leave it: no colour codes, and of
// a line drawn over with \r only the last drawing.
func TerminalText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if strings.Contains(s, "\x1b") {
		s = ansiCodes.ReplaceAllString(s, "")
	}
	if !strings.Contains(s, "\r") {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		lines[i] = l[strings.LastIndexByte(l, '\r')+1:]
	}
	return strings.Join(lines, "\n")
}
