package app

// The PDF form tools (alcove_pdf_form_fields, alcove_pdf_form_fill): an
// agent reads a form's fields and has it filled in, in a new file. Only
// files under the directory the runtime was started in are read or written,
// whatever path the agent names.

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
	"github.com/yiyiSmallti/precinct-alcove/internal/hostipc"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
)

//go:embed pdf_mcp.js
var pdfAdapter string

// A distinct IPC target, outside the namespace of all plugin tokens: the
// workspace and the directory the tools work in.
const pdfOwner = "pdf:"

const maxPDFFormBytes = 256 << 20

func (a *App) pdfServer(ws, dir string) (mcpConfigServer, bool) {
	if ws == "" || a.cfg.Node == "" || !a.pluginChan.started {
		return mcpConfigServer{}, false
	}
	env := map[string]string{}
	for _, kv := range a.pluginChan.ownerEnv(pdfOwner + ws + "\x00" + dir) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for _, k := range mcpWithheldEnv {
		env[k] = ""
	}
	return mcpConfigServer{Command: a.cfg.Node, Args: []string{"--input-type=commonjs", "-e", pdfAdapter}, Env: env}, true
}

type pdfFormArgs struct {
	Path, Output string
	Values       map[string]any
}

// pdfCall is one tool call of an agent in the workspace and directory of
// scope.
func (a *App) pdfCall(ctx context.Context, scope, method string, params json.RawMessage) (any, error) {
	ws, dir, ok := strings.Cut(scope, "\x00")
	var q struct {
		Tool string
		Args pdfFormArgs
	}
	w, err := a.Workspaces.Find(ws)
	if method != "pdf.call" || !ok || err != nil || w == nil || json.Unmarshal(params, &q) != nil {
		return nil, &jsonrpc.Error{Code: hostipc.CodeUnauthorized, Message: "PDF 表单工具现在不可用"}
	}
	if dir == "" {
		dir = w.Dir
	}
	text, err := pdfFormTool(ctx, dir, q.Tool, q.Args)
	if err != nil {
		text = err.Error()
	}
	return map[string]any{"ok": err == nil, "text": text}, nil
}

func pdfFormTool(ctx context.Context, dir, tool string, in pdfFormArgs) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", errors.New("工作目录打不开")
	}
	defer root.Close()
	src, err := localName(dir, in.Path)
	if err != nil {
		return "", err
	}
	info, err := root.Stat(src)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("找不到 %s", in.Path)
	case err != nil || !info.Mode().IsRegular():
		return "", fmt.Errorf("%s 不是能读的文件", in.Path)
	case info.Size() > maxPDFFormBytes:
		return "", errors.New("PDF 超过 256 MiB，读不了表单")
	}
	data, err := root.ReadFile(src)
	if err != nil {
		return "", err
	}
	switch tool {
	case "alcove_pdf_form_fields":
		fields, err := editorx.PDFFormFields(ctx, data)
		if err != nil {
			return "", err
		}
		if len(fields) == 0 {
			return "这份 PDF 没有可以填写的表单字段（AcroForm）。", nil
		}
		b, err := json.MarshalIndent(fields, "", " ")
		return fmt.Sprintf("%d 个字段：\n%s", len(fields), b), err
	case "alcove_pdf_form_fill":
		dst, err := localName(dir, in.Output)
		if err != nil {
			return "", err
		}
		if !strings.EqualFold(filepath.Ext(dst), ".pdf") {
			return "", errors.New("output 要以 .pdf 结尾")
		}
		if len(in.Values) == 0 {
			return "", errors.New("values 里没有要填的字段")
		}
		values := map[string][]string{}
		for name, v := range in.Values {
			values[name] = pdfFormValue(v)
		}
		out, err := editorx.FillPDFFormData(ctx, data, values)
		if err != nil {
			return "", err
		}
		if d := filepath.Dir(dst); d != "." {
			if err := root.MkdirAll(d, 0o755); err != nil {
				return "", err
			}
		}
		f, err := root.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()|0o200)
		if errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("%s 已经存在，换一个 output", in.Output)
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(out)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			root.Remove(dst)
			return "", err
		}
		return fmt.Sprintf("填好了 %d 个字段，写到了 %s。", len(values), filepath.ToSlash(dst)), nil
	}
	return "", errors.New("没有这个工具")
}

// localName is path as a name under dir: relative, or absolute inside it.
func localName(dir, path string) (string, error) {
	p := filepath.FromSlash(strings.TrimSpace(path))
	if p == "" {
		return "", errors.New("没有给文件路径")
	}
	if filepath.IsAbs(p) {
		rel, err := filepath.Rel(dir, p)
		if real, rerr := filepath.EvalSymlinks(dir); (err != nil || !filepath.IsLocal(rel)) && rerr == nil {
			rel, err = filepath.Rel(real, p)
		}
		if err != nil {
			return "", fmt.Errorf("只能读写工作目录里的文件：%s", path)
		}
		p = rel
	}
	if !filepath.IsLocal(p) || strings.ContainsAny(p, "\r\n\x00") {
		return "", fmt.Errorf("只能读写工作目录里的文件：%s", path)
	}
	return p, nil
}

// pdfFormValue is a value as the tool's caller gave it, as text.
func pdfFormValue(v any) []string {
	switch v := v.(type) {
	case nil:
		return []string{""}
	case string:
		return []string{v}
	case bool:
		return []string{strconv.FormatBool(v)}
	case float64:
		return []string{strconv.FormatFloat(v, 'f', -1, 64)}
	case []any:
		out := []string{}
		for _, e := range v {
			out = append(out, pdfFormValue(e)...)
		}
		return out
	}
	b, _ := json.Marshal(v)
	return []string{string(b)}
}
