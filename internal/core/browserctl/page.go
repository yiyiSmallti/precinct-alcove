package browserctl

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed page.js
var pageScript string

//go:embed log.js
var logScript string

type Page interface {
	EvalContext(context.Context, string) (any, error)
}

func script(source string, args ...any) string {
	data, _ := json.Marshal(args)
	return "(" + source + ")(..." + string(data) + ")"
}

func LogScript(op string, limit int) string { return script(logScript, op, limit) }

const maxResult = 1 << 20

// SameURL compares two page addresses, telling apart query and fragment but
// not an empty path from "/".
func SameURL(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return a == b
	}
	for _, u := range []*url.URL{ua, ub} {
		u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
		if u.Path == "" && u.Host != "" {
			u.Path = "/"
		}
	}
	return ua.String() == ub.String()
}

// Run executes a validated, already authorized DOM command. Re-check the
// approved URL in the same JS turn as a sensitive action, including upload.
func Run(ctx context.Context, p Page, c Command, approvedURL string) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch c.Op {
	case "capture_start", "capture_stop", "console", "network":
		return p.EvalContext(ctx, LogScript(c.Op, c.Limit))
	case "eval":
		if approvedURL == "" {
			return nil, errors.New("脚本需要用户确认")
		}
		v, err := p.EvalContext(ctx, reviewedExpr(c.Expression, approvedURL))
		if err != nil && strings.HasPrefix(err.Error(), "SyntaxError") {
			// Not an expression: the body of a function. It failed to
			// compile, so nothing ran twice; what a script throws has the
			// host's own prefix.
			v, err = p.EvalContext(ctx, reviewedBody(c.Expression, approvedURL))
		}
		if err != nil {
			return nil, err
		}
		if data, err := json.Marshal(v); err != nil || len(data) > maxResult {
			return nil, errors.New("脚本结果过大，请缩小范围")
		}
		return map[string]any{"result": v}, nil
	case "wait":
		return wait(ctx, p, c, approvedURL)
	}
	var files []upload
	if c.Op == "upload" {
		if approvedURL == "" {
			return nil, errors.New("上传需要确认目标页面")
		}
		var err error
		files, err = readFiles(c.Root, c.Files)
		if err != nil {
			return nil, err
		}
		c.Files = nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if approvedURL == "" {
		approvedURL = c.ExpectURL
	}
	return p.EvalContext(ctx, script(pageScript, c.Op, c, files, approvedURL))
}

// reviewedExpr runs an expression as it was reviewed, on the page it was
// reviewed for; reviewedBody a function's body.
func reviewedExpr(code, approvedURL string) string {
	return "(async () => { " + onlyAt(approvedURL) + " return (\n" + strings.TrimRight(code, " \t\r\n;") + "\n) })()"
}

func reviewedBody(code, approvedURL string) string {
	return onlyAt(approvedURL) + "\n" + code
}

func onlyAt(approvedURL string) string {
	return script(`(url) => { if (location.href !== new URL(url).href) throw Error('页面已变化，脚本没有执行') }`, approvedURL) + ";"
}

func wait(ctx context.Context, p Page, c Command, approvedURL string) (any, error) {
	ms := 25000
	if c.Timeout != nil {
		ms = *c.Timeout
	}
	duration := time.Duration(ms) * time.Millisecond
	if !c.conditional() {
		timer := time.NewTimer(duration)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return map[string]int{"waited": ms}, nil
		}
	}
	query := script(pageScript, c.Op, c, nil, approvedURL)
	if c.Fn != "" {
		if approvedURL == "" {
			return nil, errors.New("脚本需要用户确认")
		}
		// The expression itself is executable code, separately reviewed in the UI.
		query = "(async()=>{if (!await " + query + ") return false; const result=(" + c.Fn + "\n); return !!(await (typeof result==='function'?result():result))})()"
	}
	timeout := fmt.Errorf("等待条件超时（%d 毫秒）", ms)
	ctx, cancel := context.WithTimeoutCause(ctx, duration, timeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		ready, err := p.EvalContext(ctx, query)
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		if err != nil {
			return nil, err
		}
		if ready == true {
			return map[string]bool{"ready": true}, nil
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-ticker.C:
		}
	}
}

type upload struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Data []byte `json:"data"`
}

func readFiles(dir string, names []string) ([]upload, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var files []upload
	var left int64 = 16 << 20
	for _, name := range names {
		path := filepath.FromSlash(name)
		if filepath.IsAbs(path) {
			path, err = filepath.Rel(dir, path)
			if err != nil {
				return nil, err
			}
		}
		if !filepath.IsLocal(path) || strings.ContainsAny(path, "\r\n\x00") {
			return nil, errors.New("只能上传工作目录中的文件")
		}
		info, err := root.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > left {
			return nil, errors.New("请选择工作目录中的常规文件，合计不超过 16 MiB")
		}
		f, err := root.Open(path)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, left+1))
		f.Close()
		if err != nil {
			return nil, err
		}
		left -= int64(len(data))
		if left < 0 {
			return nil, errors.New("上传文件合计超过 16 MiB")
		}
		files = append(files, upload{filepath.Base(path), mime.TypeByExtension(filepath.Ext(path)), data})
	}
	return files, nil
}
