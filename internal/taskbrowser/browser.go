// Package taskbrowser renders a local page for one sandboxed Index process.
// Only this broker holds a workspace handle. Chromium sees a synthetic origin,
// never a file URL, local server, workspace path or persistent browser profile.
package taskbrowser

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed render.cjs
var driver string

type Browser struct {
	root          *os.Root
	node, modules string
}

func Open(dir, node, modules string) (*Browser, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Browser{root, node, modules}, nil
}

func (b *Browser) Close() { b.root.Close() }

type options struct {
	Page   string `json:"page"`
	Output string `json:"output"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Steps  []struct {
		Action string `json:"action"`
		Value  string `json:"value"`
		Popup  bool   `json:"popup"`
	} `json:"steps"`
}

func local(name string) bool {
	return name != "." && fs.ValidPath(name) && filepath.IsLocal(name) && !strings.ContainsAny(name, "\x00\r\n\\:")
}

func parse(raw json.RawMessage) (options, error) {
	q := options{Width: 1440, Height: 900}
	if len(raw) > 64<<10 || json.Unmarshal(raw, &q) != nil || len(q.Steps) > 32 {
		return q, errors.New("截图参数无效，最多 32 步")
	}
	q.Page = strings.TrimPrefix(q.Page, "./")
	q.Output = strings.TrimPrefix(q.Output, "./")
	ext := strings.ToLower(filepath.Ext(q.Page))
	if !local(q.Page) || (ext != ".html" && ext != ".htm") || !local(q.Output) || !strings.EqualFold(filepath.Ext(q.Output), ".png") {
		return q, errors.New("请使用当前任务内的 HTML 和 PNG 相对路径")
	}
	if q.Width < 1 || q.Height < 1 || q.Width > 4096 || q.Height > 4096 {
		return q, errors.New("截图宽高应在 1 到 4096 像素之间")
	}
	return q, nil
}

// Bound both individual responses and total bytes, including repeated loads.
// Check the opened file itself to reject hardlinks and special files.
func (b *Browser) resource(name string, left *int64) ([]byte, error) {
	if !local(name) {
		return nil, fs.ErrPermission
	}
	f, err := openRegular(b.root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, min(*left, 32<<20)+1))
	*left -= int64(len(data))
	if err != nil || *left < 0 || len(data) > 32<<20 {
		return nil, fs.ErrPermission
	}
	return data, nil
}

func (b *Browser) save(name string, data []byte) error {
	dir := filepath.Dir(name)
	if err := b.root.MkdirAll(dir, 0700); err != nil {
		return err
	}
	parent, err := b.root.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	base := filepath.Base(name)
	if fi, err := parent.Lstat(base); err == nil && !fi.Mode().IsRegular() {
		return fs.ErrPermission
	}
	// Never truncate a symlink or a file linked into the workspace.
	tmp := ".shot-" + rand.Text()
	f, err := parent.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer parent.Remove(tmp)
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return parent.Rename(tmp, base)
}

type message struct {
	Resource string
	Error    string
	PNG      []byte
	Title    string
	Text     string
}

// Limit concurrent Chromium processes even when many bots render at once.
var slots = make(chan struct{}, 3)

// Use a pipe for every request, including subresources and new tabs. No
// directory supplied by the page is ever used to resolve driver code.
func (b *Browser) Render(ctx context.Context, raw json.RawMessage) (any, error) {
	q, err := parse(raw)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(b.node) || !filepath.IsAbs(b.modules) {
		return nil, errors.New("缺少隔离浏览器运行环境")
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	tmp, err := os.MkdirTemp("", "alcove-html-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	cmd := exec.CommandContext(ctx, b.node, "--input-type=commonjs", "-e", driver, filepath.Join(b.modules, "playwright-core"))
	cmd.Dir = tmp
	cmd.Env = []string{"HOME=" + tmp, "TMPDIR=" + tmp, "LANG=en_US.UTF-8", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		in.Close()
		cancel()
		cmd.Wait()
	}()
	enc := json.NewEncoder(in)
	if err = enc.Encode(q); err != nil {
		return nil, err
	}
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 100<<20)
	left := int64(96 << 20)
	for n := 0; lines.Scan(); n++ {
		var m message
		if err = json.Unmarshal(lines.Bytes(), &m); err != nil {
			return nil, errors.New("隔离浏览器返回数据无效")
		}
		if m.Error != "" {
			return nil, errors.New(m.Error)
		}
		if m.Resource != "" {
			if n >= 2048 {
				return nil, errors.New("页面请求过多")
			}
			data, err := b.resource(m.Resource, &left)
			if err != nil && m.Resource == q.Page {
				return nil, errors.New("无法读取当前任务的 HTML 页面")
			}
			typ := mime.TypeByExtension(strings.ToLower(filepath.Ext(m.Resource)))
			if typ == "" {
				typ = "application/octet-stream"
			}
			if err = enc.Encode(map[string]any{"data": data, "type": typ}); err != nil {
				return nil, err
			}
			continue
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(m.PNG))
		if err != nil || cfg.Width != q.Width || cfg.Height != q.Height {
			return nil, errors.New("截图分辨率不匹配")
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if err = b.save(q.Output, m.PNG); err != nil {
			return nil, fmt.Errorf("无法保存到当前工作区 %q", q.Output)
		}
		return map[string]any{"output": q.Output, "width": cfg.Width, "height": cfg.Height, "title": m.Title, "text": m.Text}, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errors.New("隔离浏览器意外退出，请检查浏览器和运行环境")
}
