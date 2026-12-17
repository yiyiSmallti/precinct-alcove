package shell

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/jsonschema"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/publicweb"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

const (
	schemaSource  = "JSON Schema"
	schemaPause   = 250 * time.Millisecond
	schemaTimeout = 20 * time.Second
	maxSchema     = 8 << 20
)

// editSchema is the schema a JSON file being edited names in $schema. One in
// the workspace is read as it is; one on the web is downloaded once the user
// asks for it, and kept.
type editSchema struct {
	on      bool
	seen    uint64 // the version last looked at, plus one
	changed time.Time
	busy    bool
	again   bool // look at the same text again, the schema having come

	addr   string // what $schema leads to
	schema *jsonschema.Schema
	root   *jsonschema.Node // of rootAt, for what the pointer rests on
	rootAt uint64
	ask    string // what to download, "" for nothing
	host   string
	said   string // the error last said

	loading bool
	failed  string
}

// schemaLook is what one look at the text found.
type schemaLook struct {
	addr   string
	schema *jsonschema.Schema
	root   *jsonschema.Node
	found  []jsonschema.Problem
	err    error
}

func (s *Shell) schemas(e *fileEdit) jsonschema.Source {
	src := jsonschema.Source{Root: e.root, Fetch: s.fetchSchema}
	if s.App != nil {
		src.Cache = filepath.Join(s.App.Layout.Root, "schemas")
	}
	return src
}

func (s *Shell) fetchSchema(ctx context.Context, addr string) ([]byte, error) {
	web := s.webPages()
	p, err := web.Fetcher.Get(ctx, publicweb.Ask{URL: addr, Accept: "application/schema+json, application/json, */*;q=0.5", Max: maxSchema,
		Type: func(mime string) bool { return !strings.Contains(mime, "html") }})
	return p.Body, err
}

// webPages reads pages of the public web with the user's network settings.
func (s *Shell) webPages() *publicweb.Previews {
	w := &s.writing
	w.once.Do(func() {
		w.web = &publicweb.Previews{}
		if a := s.App; a != nil && a.ChatLinks.Manager != nil {
			w.web.Fetcher.Proxy = func(ctx context.Context) func(*url.URL) (*url.URL, error) { return a.ChatLinks.Proxy(ctx) }
		}
	})
	return w.web
}

func (s *Shell) initSchema(fp *filePreviewState, e *fileEdit) {
	sc := &e.schema
	if sc.on = fp.meta.Kind == filepreview.KindJSON && !e.long; !sc.on {
		return
	}
	complete, hover := e.st.OnCompletion, e.st.OnHover
	e.st.OnCompletion = func(r editor.CompletionRequest) {
		if sc.schema == nil {
			if complete != nil {
				complete(r)
			}
			return
		}
		start, list := sc.schema.Complete(e.buf.String(), r.Offset)
		items := make([]editor.Completion, 0, len(list))
		for _, x := range list {
			kind := editor.CompletionConstant
			if x.Name {
				kind = editor.CompletionField
			}
			items = append(items, editor.Completion{Label: x.Label, Detail: schemaTypes(x.Detail), Kind: kind, Insert: x.Insert, Documentation: x.Doc})
		}
		e.st.ShowCompletions(start, items)
	}
	e.st.OnHover = func(r editor.HoverRequest) {
		if sc.schema == nil || sc.root == nil || sc.rootAt != r.Version {
			if hover != nil {
				hover(r)
			}
			return
		}
		start, end, title, kind, doc := sc.schema.Hover(sc.root, r.Offset)
		if kind == "" && doc == "" {
			if hover != nil {
				hover(r)
			}
			return
		}
		head := title
		if kind != "" {
			head = strings.TrimPrefix(title+"："+schemaTypes(kind), "：")
		}
		e.st.ShowHover(start, end, head, func(c *ui.Context) {
			if doc != "" {
				ui.Text(c, clipRunes(doc, 600)).FontSize(12).TextColor(c.Theme().TextMuted).MaxWidth(360)
			}
		})
	}
}

// schemaFrame checks the text as it rests, and asks before a schema is
// downloaded.
func (s *Shell) schemaFrame(c *ui.Context, pal *palette, _ *wsView, fp *filePreviewState, e *fileEdit) {
	sc := &e.schema
	if !sc.on {
		return
	}
	at := e.buf.Version() + 1
	if sc.seen != at {
		if sc.seen != 0 {
			sc.changed = c.Now()
		}
		sc.seen, sc.again = at, true
	}
	if sc.again && !sc.busy {
		if wait := schemaPause - c.Now().Sub(sc.changed); wait > 0 && !sc.changed.IsZero() {
			c.After(wait)
		} else {
			sc.busy, sc.again = true, false
			s.lookAtSchema(fp, e)
		}
	}
	if sc.ask == "" || s.writing.noSchema[sc.ask] {
		return
	}
	title, note := tx("要下载检查规则吗"), fmt.Sprintf(tx("这个文件写明按 %s 上的规则检查。下载后会标出不符合的地方，并在输入时给出提示。"), sc.host)
	if sc.failed != "" {
		title, note = tx("检查规则没有下载成功"), sc.failed
	}
	askBar(c, pal, title, note, func() {
		if sc.loading {
			ui.Spinner(c).Size(14, 14)
			ui.Text(c, tx("正在下载…")).FontSize(12).TextColor(c.Theme().TextMuted)
			return
		}
		label := tx("下载规则")
		if sc.failed != "" {
			label = tx("重试")
		}
		if smallButton(c, btnPrimary, label).Clicked() {
			s.downloadSchema(e)
		}
		if smallButton(c, btnGhost, tx("不用")).Clicked() {
			if s.writing.noSchema == nil {
				s.writing.noSchema = map[string]bool{}
			}
			s.writing.noSchema[sc.ask] = true
		}
	})
}

func (s *Shell) lookAtSchema(fp *filePreviewState, e *fileEdit) {
	sc := &e.schema
	version, text := e.buf.Version(), e.buf.String()
	src, old, was := s.schemas(e), sc.schema, sc.addr
	var l schemaLook
	s.aside(func() { l = schemaOf(src, fp.path, text, old, was) }, func() {
		sc.busy = false
		if e.closed {
			return
		}
		sc.addr, sc.schema, sc.root, sc.rootAt = l.addr, l.schema, l.root, version
		sc.ask, sc.host = "", ""
		if l.schema != nil {
			if miss := l.schema.Missing(); len(miss) > 0 {
				r := jsonschema.Remote{URL: miss[0]}
				// Its own address: those it refers to come along.
				sc.ask, sc.host = l.addr, r.Host()
			}
		}
		if r, ok := errors.AsType[*jsonschema.Remote](l.err); ok {
			sc.ask, sc.host = l.addr, r.Host()
		} else if l.err != nil && l.err.Error() != sc.said {
			sc.said = l.err.Error()
			e.setStatus(tx("检查规则读不了：") + describe(l.err))
		}
		var ds []editor.Diagnostic
		for _, p := range l.found {
			sev := editor.SeverityWarning
			if p.Code == jsonschema.Deprecated {
				sev = editor.SeverityHint
			}
			ds = append(ds, editor.Diagnostic{Start: p.Start, End: p.End, Severity: sev, Message: schemaProblem(p), Source: schemaSource})
		}
		setDiagnosticsOf(e.st, schemaSource, version, ds)
	})
}

// schemaOf reads text's schema, again only when it is another or its files
// changed, and checks text by it.
func schemaOf(src jsonschema.Source, path, text string, old *jsonschema.Schema, was string) schemaLook {
	var l schemaLook
	l.root, _ = jsonschema.Parse(text)
	ref := jsonschema.SchemaOf(l.root)
	if ref == "" {
		return l
	}
	if l.addr, l.err = jsonschema.Address(path, ref); l.err != nil {
		return l
	}
	if l.schema = old; old == nil || was != l.addr || len(old.Missing()) > 0 || old.Changed() {
		if l.schema, l.err = src.Open(l.addr); l.err != nil {
			l.schema = nil
			return l
		}
	}
	l.found = l.schema.Check(l.root)
	return l
}

func (s *Shell) downloadSchema(e *fileEdit) {
	sc := &e.schema
	addr, src := sc.ask, s.schemas(e)
	if s.writing.fetch != nil {
		src.Fetch = s.writing.fetch
	}
	ctx, cancel := context.WithTimeout(context.Background(), schemaTimeout)
	sc.loading, sc.failed = true, ""
	var err error
	s.aside(func() { err = src.Download(ctx, addr) }, func() {
		cancel()
		sc.loading = false
		if err != nil {
			sc.failed = describe(err)
			return
		}
		sc.again, sc.schema = true, nil
	})
}

// schemaTypes is the types a schema names, in words.
func schemaTypes(types string) string {
	if types == "" {
		return ""
	}
	list := strings.Split(types, "/")
	for i, t := range list {
		switch t {
		case "string":
			list[i] = tx("文字")
		case "number":
			list[i] = tx("数字")
		case "integer":
			list[i] = tx("整数")
		case "boolean":
			list[i] = tx("true 或 false")
		case "object":
			list[i] = tx("对象")
		case "array":
			list[i] = tx("数组")
		}
	}
	return strings.Join(list, " / ")
}

func schemaProblem(p jsonschema.Problem) string {
	arg := clipRunes(p.Arg, 200)
	switch p.Code {
	case jsonschema.WrongType:
		return tx("类型不对，这里应该是：") + schemaTypes(p.Arg)
	case jsonschema.NotInEnum:
		return tx("只能是这些值之一：") + arg
	case jsonschema.NotConst:
		return tx("这里只能是：") + arg
	case jsonschema.MissingName:
		return tx("缺少必填的字段：") + arg
	case jsonschema.UnknownName:
		return tx("规则里没有这个字段：") + arg
	case jsonschema.BadName:
		return tx("字段名不符合要求：") + arg
	case jsonschema.TooSmall:
		return tx("数字太小，最小是：") + arg
	case jsonschema.TooLarge:
		return tx("数字太大，最大是：") + arg
	case jsonschema.NotMultiple:
		return tx("应该是它的整数倍：") + arg
	case jsonschema.TooShort:
		return tx("文字太短，至少要有的字数：") + arg
	case jsonschema.TooLong:
		return tx("文字太长，最多的字数：") + arg
	case jsonschema.NotMatching:
		return tx("格式不对，应该符合：") + arg
	case jsonschema.TooFewItems:
		return tx("项目太少，至少要有：") + arg
	case jsonschema.TooManyItems:
		return tx("项目太多，最多只能有：") + arg
	case jsonschema.NotUnique:
		return tx("这里有重复的项目")
	case jsonschema.NoItemMatches:
		return tx("没有一项符合要求")
	case jsonschema.TooFewNames:
		return tx("字段太少，至少要有：") + arg
	case jsonschema.TooManyNames:
		return tx("字段太多，最多只能有：") + arg
	case jsonschema.Forbidden:
		return tx("这里不能写内容")
	case jsonschema.MatchesNone:
		return tx("不符合允许的任何一种写法")
	case jsonschema.MatchesMany:
		return tx("同时符合多种写法，只能符合一种")
	case jsonschema.Deprecated:
		return tx("这个字段已经不推荐使用")
	}
	return tx("不符合规则")
}
