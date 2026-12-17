package jsonschema

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

const (
	maxSchemaBytes = 4 << 20
	maxDocs        = 40 // schemas one schema leads to
)

// Remote is a schema on the web that has not been downloaded.
type Remote struct{ URL string }

func (r *Remote) Error() string { return "schema 还没有下载：" + r.URL }

// Host is where it would be downloaded from.
func (r *Remote) Host() string {
	u, err := url.Parse(r.URL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// Source is where schemas come from: files of the workspace at Root, and
// those downloaded before, kept in Cache. Fetch downloads one; nothing but
// Download calls it.
type Source struct {
	Root  string
	Cache string
	Fetch func(ctx context.Context, url string) ([]byte, error)
}

// SchemaOf is the schema a JSON text names, "" for none.
func SchemaOf(root *Node) string { return root.Get("$schema").text() }

// Address is the address of ref, as the JSON file at path names it.
func Address(path, ref string) (string, error) {
	return join(fileAddress(path), ref)
}

func fileAddress(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// join is ref as a schema at base names it.
func join(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	// A Windows path is no address with a scheme of one letter.
	if len(ref) > 2 && ref[1] == ':' && (ref[2] == '\\' || ref[2] == '/') {
		ref = fileAddress(ref)
	}
	r, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return "", err
	}
	u := b.ResolveReference(r)
	switch u.Scheme {
	case "http":
		// Schemas name themselves by http; they are read over https alone.
		u.Scheme = "https"
	case "https":
	case "file":
		if b.Scheme != "file" {
			return "", errors.New("网上的 schema 不能引用本机文件")
		}
	case "urn", "tag":
	default:
		return "", fmt.Errorf("不支持的 schema 地址：%s", ref)
	}
	return u.String(), nil
}

// doc is a schema that has been read.
type doc struct {
	addr string
	root *Node
	ids  map[string]*place // "", "#anchor", and whole addresses of $id
	to   []string          // the documents its references lead to
	mod  time.Time
	path string
}

// place is a schema within a document: what its references are from.
type place struct {
	node *Node
	base string
	doc  *doc
}

// Schema is a schema with what it refers to, ready to check texts.
type Schema struct {
	root *place
	docs map[string]*doc
	// missing are the schemas it refers to that were not downloaded.
	missing []string
	re      patterns
}

// Open reads the schema at addr with those it refers to. The error is a
// *Remote when it has not been downloaded.
func (s Source) Open(addr string) (*Schema, error) {
	out := &Schema{docs: map[string]*doc{}}
	file, _, _ := strings.Cut(addr, "#")
	todo := []string{file}
	for len(todo) > 0 && len(out.docs) < maxDocs {
		a := todo[0]
		todo = todo[1:]
		if out.docs[a] != nil {
			continue
		}
		if known := out.byID(a); known != nil {
			continue
		}
		d, err := s.read(a)
		if err != nil {
			if a == file {
				return nil, err
			}
			out.missing = append(out.missing, a)
			continue
		}
		out.docs[a] = d
		todo = append(todo, d.refs()...)
	}
	if out.root = out.find(addr, nil); out.root == nil {
		return nil, errors.New("schema 里没有这一部分：" + addr)
	}
	return out, nil
}

// Missing are the schemas on the web it refers to that could be downloaded.
func (s *Schema) Missing() []string {
	var out []string
	for _, a := range s.missing {
		if strings.HasPrefix(a, "https:") {
			out = append(out, a)
		}
	}
	return out
}

// Changed reports whether a file it was read from is another now.
func (s *Schema) Changed() bool {
	for _, d := range s.docs {
		if st, err := os.Stat(d.path); err != nil || !st.ModTime().Equal(d.mod) {
			return true
		}
	}
	return false
}

func (s Source) read(addr string) (*doc, error) {
	u, err := url.Parse(addr)
	if err != nil {
		return nil, err
	}
	var path string
	switch u.Scheme {
	case "file":
		path = filepath.FromSlash(u.Path)
		if runtime.GOOS == "windows" {
			path = strings.TrimPrefix(path, `\`)
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, errors.New("找不到 schema 文件：" + filepath.Base(path))
		}
		root, err := filepath.EvalSymlinks(s.Root)
		if err != nil || !editorx.Within(root, real) {
			return nil, errors.New("schema 文件在工作区以外")
		}
		path = real
	case "https":
		path = s.kept(addr)
		if _, err := os.Stat(path); err != nil {
			return nil, &Remote{URL: addr}
		}
	default:
		return nil, errors.New("读不了这个地址的 schema：" + addr)
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxSchemaBytes {
		return nil, errors.New("schema 文件太大")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d, err := parseDoc(addr, string(data))
	if err != nil {
		return nil, err
	}
	d.path, d.mod = path, st.ModTime()
	return d, nil
}

func (s Source) kept(addr string) string {
	sum := sha256.Sum256([]byte(addr))
	return filepath.Join(s.Cache, hex.EncodeToString(sum[:16])+".json")
}

// Download gets the schema at addr, and those it refers to, from the web.
// Files of the workspace it starts from are read as Open reads them.
func (s Source) Download(ctx context.Context, addr string) error {
	addr, _, _ = strings.Cut(addr, "#")
	seen := map[string]bool{}
	todo := []string{addr}
	for len(todo) > 0 && len(seen) < maxDocs {
		a := todo[0]
		todo = todo[1:]
		if seen[a] {
			continue
		}
		seen[a] = true
		d, err := s.read(a)
		if r, ok := errors.AsType[*Remote](err); ok {
			d, err = s.download(ctx, r.URL)
		}
		if err != nil {
			if a == addr {
				return err
			}
			continue // what refers to it stays unchecked
		}
		todo = append(todo, d.refs()...)
	}
	return nil
}

func (s Source) download(ctx context.Context, addr string) (*doc, error) {
	data, err := s.Fetch(ctx, addr)
	if err != nil {
		return nil, err
	}
	if len(data) > maxSchemaBytes {
		return nil, errors.New("schema 文件太大")
	}
	d, err := parseDoc(addr, string(data))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.Cache, 0o700); err != nil {
		return nil, err
	}
	return d, fsutil.WriteFile(s.kept(addr), data, 0o600)
}

func parseDoc(addr, text string) (*doc, error) {
	root, ok := Parse(text)
	if !ok || root.Kind != Object && root.Kind != Bool {
		return nil, errors.New("读到的内容不是有效的 JSON Schema")
	}
	d := &doc{addr: addr, root: root, ids: map[string]*place{}}
	d.ids[addr] = &place{root, addr, d}
	d.index(root, addr, addr, 0)
	return d, nil
}

// index notes the places a document names by $id and $anchor, and what it
// refers to. References are read from where the document is, which is base;
// name is the same by the $id it gives itself, when that is another.
func (d *doc) index(n *Node, base, name string, depth int) {
	if depth > maxDepth {
		return
	}
	switch n.Kind {
	case Array:
		for _, v := range n.Items {
			d.index(v, base, name, depth+1)
		}
	case Object:
		id := n.Get("$id").text()
		if id == "" && depth == 0 {
			id = n.Get("id").text() // draft 4
		}
		if strings.HasPrefix(id, "#") {
			d.ids[base+id] = &place{n, base, d} // an anchor of drafts 6 and 7
		} else if id != "" {
			own, err := join(base, id)
			known, err2 := join(name, id)
			own, _, _ = strings.Cut(own, "#")
			known, _, _ = strings.Cut(known, "#")
			if depth > 0 && err == nil {
				base = own
				d.ids[base] = &place{n, base, d}
			}
			if err2 == nil {
				name = known
				d.ids[name] = &place{n, base, d}
			}
		}
		for _, key := range []string{"$anchor", "$dynamicAnchor"} {
			if a := n.Get(key).text(); a != "" {
				d.ids[base+"#"+a] = &place{n, base, d}
			}
		}
		for _, m := range n.Members {
			switch m.Name {
			case "enum", "const", "default", "examples":
				continue // data, not schemas
			case "$ref", "$dynamicRef":
				if u, err := join(base, m.Value.text()); err == nil && m.Value.text() != "" {
					u, _, _ = strings.Cut(u, "#")
					d.to = append(d.to, u)
				}
			}
			d.index(m.Value, base, name, depth+1)
		}
	}
}

// refs are the other documents it refers to.
func (d *doc) refs() []string {
	var out []string
	for _, u := range d.to {
		if d.ids[u] == nil && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

func (s *Schema) byID(addr string) *place {
	for _, d := range s.docs {
		if p := d.ids[addr]; p != nil {
			return p
		}
	}
	return nil
}

// find is the place at an address, nil when it is not here.
func (s *Schema) find(addr string, from *place) *place {
	file, part, _ := strings.Cut(addr, "#")
	var at *place
	if from != nil {
		at = from.doc.ids[file]
	}
	if at == nil {
		at = s.byID(file)
	}
	if at == nil {
		return nil
	}
	if part == "" {
		return at
	}
	if raw, err := url.PathUnescape(part); err == nil {
		part = raw
	}
	if !strings.HasPrefix(part, "/") {
		return at.doc.ids[at.base+"#"+part]
	}
	n, base := at.node, at.base
	for _, step := range strings.Split(part[1:], "/") {
		step = strings.ReplaceAll(strings.ReplaceAll(step, "~1", "/"), "~0", "~")
		switch n.Kind {
		case Object:
			n = n.Get(step)
		case Array:
			i := 0
			if _, err := fmt.Sscanf(step, "%d", &i); err != nil || i < 0 || i >= len(n.Items) {
				return nil
			}
			n = n.Items[i]
		default:
			return nil
		}
		if n == nil {
			return nil
		}
		if id := n.Get("$id").text(); id != "" && !strings.HasPrefix(id, "#") {
			if u, err := join(base, id); err == nil {
				base = u
			}
		}
	}
	return &place{n, base, at.doc}
}
