package forge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// filePatches takes a whole diff apart by file: each file's part under its
// new name, or its old one when it was deleted.
func filePatches(diff string) map[string]string {
	out := map[string]string{}
	_, rest, ok := strings.Cut("\n"+diff, "\ndiff --git ")
	for ok {
		var part string
		part, rest, ok = strings.Cut(rest, "\ndiff --git ")
		name := ""
		for _, l := range strings.Split(part, "\n") {
			if strings.HasPrefix(l, "@@") {
				break
			}
			switch {
			case strings.HasPrefix(l, "--- "), strings.HasPrefix(l, "+++ "):
				if p := patchName(l[4:]); p != "/dev/null" {
					name = p[min(2, len(p)):] // without its a/ or b/
				}
			case strings.HasPrefix(l, "rename to "):
				name = patchName(strings.TrimPrefix(l, "rename to "))
			}
		}
		if name != "" {
			out[name] = "diff --git " + part + "\n"
		}
	}
	return out
}

// patchName is a name as a diff writes it: quoted when it has other than
// plain letters, and ended by a tab when it has a space.
func patchName(s string) string {
	s = strings.TrimRight(s, "\t\r")
	if strings.HasPrefix(s, `"`) {
		if v, err := strconv.Unquote(s); err == nil {
			return v
		}
	}
	return s
}

const blobMax = 1 << 20

// azureDiff compares a file's two versions here: Azure's API gives the
// content of each, and no diff.
func (c *client) azureDiff(ctx context.Context, f Item) (string, error) {
	dir, err := os.MkdirTemp("", "alcove-diff-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	for name, id := range map[string]string{"old": f.Old, "new": f.New} {
		text := ""
		if id != "" {
			if !safeID.MatchString(id) {
				return "", errors.New("文件版本无效")
			}
			if err := c.get(ctx, "/blobs/"+id+"?$format=text", &text); err != nil {
				return "", err
			}
		}
		if len(text) > blobMax {
			return "", errors.New("文件太大，请在浏览器里查看差异")
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			return "", err
		}
	}
	cmd := exec.CommandContext(ctx, "git", "-c", "core.autocrlf=false", "-c", "core.safecrlf=false",
		"diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--", "old", "new")
	cmd.Dir = dir
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) { // 1: they differ
		return "", fmt.Errorf("比较文件失败：%w", err)
	}
	if len(out) == 0 {
		return "", errors.New("内容没有变化")
	}
	if !strings.Contains(string(out), "\n@@") {
		return "", errors.New("二进制文件，没有可显示的差异")
	}
	return string(out), nil
}
