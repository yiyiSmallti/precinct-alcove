// Package editorx implements pure-Go editor logic: save transforms and local
// code formatters, lightweight symbol/reference indexing, Markdown formatting
// helpers, CSV table editing, Jupyter notebook editing and Python cell
// execution, and PDF text search.
package editorx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const defaultFormatTimeout = 10 * time.Second

// ResolveLineEnding chooses the line ending for a buffer based on its existing
// text and the user's EndOfLine preference ("auto", "lf", "crlf"). Files that
// already contain line breaks keep their existing line ending.
func ResolveLineEnding(existingText, pref string, isWindows bool) string {
	if strings.Contains(existingText, "\r\n") {
		return "\r\n"
	}
	if strings.Contains(existingText, "\n") {
		return "\n"
	}
	switch pref {
	case "crlf":
		return "\r\n"
	case "lf":
		return "\n"
	default:
		if isWindows {
			return "\r\n"
		}
		return "\n"
	}
}

// ApplyFinalNewline appends lineEnding when text is non-empty (ignoring a
// leading UTF-8 BOM) and does not already end with a line break.
func ApplyFinalNewline(text, lineEnding string) string {
	trimmedBOM := strings.TrimPrefix(text, "\uFEFF")
	if trimmedBOM == "" {
		return text
	}
	if strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\r") {
		return text
	}
	if lineEnding == "" {
		lineEnding = "\n"
	}
	return text + lineEnding
}

// FormatCode formats content for filePath using customCmd if set, otherwise an
// installed local formatter matching the file extension (gofmt, biome,
// prettier, ruff, black, rustfmt, shfmt, or built-in JSON indentation).
// When no formatter is available for the file type, it returns content
// unchanged with tool="" and err=nil.
func FormatCode(ctx context.Context, filePath, workspaceDir, content, customCmd string) (formatted, tool string, changed bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fctx, cancel := context.WithTimeout(ctx, defaultFormatTimeout)
	defer cancel()

	if strings.TrimSpace(customCmd) != "" {
		out, ferr := runCustomFormatter(fctx, customCmd, filePath, workspaceDir, content)
		if ferr != nil {
			return content, customCmd, false, ferr
		}
		return out, customCmd, out != content, nil
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	switch ext {
	case ".go":
		if bin, ok := lookBin(workspaceDir, "gofmt"); ok {
			out, ferr := runStdinFormatter(fctx, workspaceDir, bin, nil, content)
			if ferr != nil {
				return content, "gofmt", false, ferr
			}
			return out, "gofmt", out != content, nil
		}
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts",
		".css", ".scss", ".less", ".html", ".htm", ".yaml", ".yml",
		".md", ".markdown", ".vue", ".svelte", ".graphql", ".gql":
		if bin, ok := lookNodeOrPath(workspaceDir, "biome"); ok && isBiomeExt(ext) {
			out, ferr := runStdinFormatter(fctx, workspaceDir, bin, []string{"format", "--stdin-file-path", filePath}, content)
			if ferr != nil {
				return content, "biome", false, ferr
			}
			return out, "biome", out != content, nil
		}
		if bin, ok := lookNodeOrPath(workspaceDir, "prettier"); ok {
			out, ferr := runStdinFormatter(fctx, workspaceDir, bin, []string{"--stdin-filepath", filePath}, content)
			if ferr != nil {
				return content, "prettier", false, ferr
			}
			return out, "prettier", out != content, nil
		}
	case ".json":
		if bin, ok := lookNodeOrPath(workspaceDir, "biome"); ok {
			out, ferr := runStdinFormatter(fctx, workspaceDir, bin, []string{"format", "--stdin-file-path", filePath}, content)
			if ferr != nil {
				return content, "biome", false, ferr
			}
			return out, "biome", out != content, nil
		}
		if bin, ok := lookNodeOrPath(workspaceDir, "prettier"); ok {
			out, ferr := runStdinFormatter(fctx, workspaceDir, bin, []string{"--stdin-filepath", filePath}, content)
			if ferr != nil {
				return content, "prettier", false, ferr
			}
			return out, "prettier", out != content, nil
		}
		out, ferr := formatJSONBuiltin(content)
		if ferr != nil {
			return content, "json", false, ferr
		}
		return out, "json", out != content, nil
	case ".py":
		if bin, ok := lookBin(workspaceDir, "ruff"); ok {
			out, ferr := runStdinFormatter(fctx, workspaceDir, bin, []string{"format", "--stdin-filename", filePath, "-"}, content)
			if ferr != nil {
				return content, "ruff", false, ferr
			}
			return out, "ruff", out != content, nil
		}
		if bin, ok := lookBin(workspaceDir, "black"); ok {
			out, ferr := runStdinFormatter(fctx, workspaceDir, bin, []string{"-q", "-"}, content)
			if ferr != nil {
				return content, "black", false, ferr
			}
			return out, "black", out != content, nil
		}
	case ".rs":
		if bin, ok := lookBin(workspaceDir, "rustfmt"); ok {
			out, ferr := runStdinFormatter(fctx, workspaceDir, bin, []string{"--edition", "2021"}, content)
			if ferr != nil {
				return content, "rustfmt", false, ferr
			}
			return out, "rustfmt", out != content, nil
		}
	case ".sh", ".bash", ".zsh":
		if bin, ok := lookBin(workspaceDir, "shfmt"); ok {
			out, ferr := runStdinFormatter(fctx, workspaceDir, bin, nil, content)
			if ferr != nil {
				return content, "shfmt", false, ferr
			}
			return out, "shfmt", out != content, nil
		}
	}

	return content, "", false, nil
}

func isBiomeExt(ext string) bool {
	switch ext {
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts", ".json", ".css":
		return true
	}
	return false
}

func formatJSONBuiltin(content string) (string, error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(content), "", "  "); err != nil {
		return "", err
	}
	out := buf.String()
	if strings.HasSuffix(content, "\n") {
		out += "\n"
	}
	return out, nil
}

func runStdinFormatter(ctx context.Context, workDir, bin string, args []string, content string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Stdin = strings.NewReader(content)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

func runCustomFormatter(ctx context.Context, customCmd, filePath, workDir, content string) (string, error) {
	parts := splitCommandArgs(customCmd)
	if len(parts) == 0 {
		return content, nil
	}
	hasPlaceholder := false
	for i, p := range parts {
		if strings.Contains(p, "{file}") {
			hasPlaceholder = true
			parts[i] = strings.ReplaceAll(p, "{file}", filePath)
		}
	}
	bin := parts[0]
	args := parts[1:]
	if !filepath.IsAbs(bin) && !strings.ContainsAny(bin, `/\`) {
		if resolved, ok := lookNodeOrPath(workDir, bin); ok {
			bin = resolved
		}
	}
	if !hasPlaceholder {
		return runStdinFormatter(ctx, workDir, bin, args, content)
	}
	// When {file} is referenced, format via a temporary sibling file so we never
	// corrupt the user's on-disk file on failure, and read stdout if emitted
	// otherwise the modified temp file.
	dir := filepath.Dir(filePath)
	ext := filepath.Ext(filePath)
	tmp, err := os.CreateTemp(dir, ".alcove-fmt-*"+ext)
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	tmpArgs := make([]string, len(args))
	for i, a := range parts[1:] {
		tmpArgs[i] = strings.ReplaceAll(a, filePath, tmpPath)
	}
	cmd := exec.CommandContext(ctx, bin, tmpArgs...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Stdin = strings.NewReader(content)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	if data, err := os.ReadFile(tmpPath); err == nil && string(data) != content {
		return string(data), nil
	}
	if stdout.Len() > 0 {
		return stdout.String(), nil
	}
	return content, nil
}

// lookNodeOrPath resolves a CLI binary inside workspace node_modules/.bin
// before falling back to PATH. On Windows, .cmd/.exe shims are preferred over
// extensionless POSIX shims.
func lookNodeOrPath(workspaceDir, name string) (string, bool) {
	if workspaceDir != "" {
		binDir := filepath.Join(workspaceDir, "node_modules", ".bin")
		var candidates []string
		if runtime.GOOS == "windows" {
			candidates = []string{name + ".cmd", name + ".exe", name + ".bat"}
		} else {
			candidates = []string{name}
		}
		for _, c := range candidates {
			p := filepath.Join(binDir, c)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, true
			}
		}
	}
	return lookBin(workspaceDir, name)
}

func lookBin(workspaceDir, name string) (string, bool) {
	if workspaceDir != "" {
		for _, sub := range []string{
			filepath.Join(".venv", "bin"),
			filepath.Join(".venv", "Scripts"),
			filepath.Join("venv", "bin"),
			filepath.Join("venv", "Scripts"),
		} {
			var candidates []string
			if runtime.GOOS == "windows" {
				candidates = []string{name + ".exe", name + ".cmd", name}
			} else {
				candidates = []string{name}
			}
			for _, c := range candidates {
				p := filepath.Join(workspaceDir, sub, c)
				if st, err := os.Stat(p); err == nil && !st.IsDir() {
					return p, true
				}
			}
		}
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	return p, true
}

// splitCommandArgs splits a command string on whitespace while honoring single
// and double quotes.
func splitCommandArgs(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	inToken := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out
}

// FormatToolSummary returns a human-readable summary of the formatting error.
func FormatToolSummary(tool string, err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	if len(msg) > 120 {
		msg = msg[:120] + "…"
	}
	if tool != "" {
		return fmt.Sprintf("%s：%s", tool, msg)
	}
	return msg
}
