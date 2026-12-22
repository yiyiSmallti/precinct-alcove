// Package development builds ordinary Alcove packages. A development
// snapshot is deliberately not an install plan and cannot start a process.
package development

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

const maxManifest = 1 << 20

func Create(dir, name string) error {
	if !pkg.ValidName(name) {
		return fmt.Errorf("无效插件名：%q", name)
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	body := fmt.Sprintf(`{
  "name": %q,
  "version": "0.1.0",
  "alcove": {
    "protocol": 1, "host": "*",
    "contributes": {
      "commands": [{"id":"open","title":"打开我的面板","action":"panel.open","target":"home"}],
      "panels": [{"id":"home","title":"我的面板","items":[{"text":"在 package.json 中修改这段话，保存后自动刷新。"}]}]
    }
  }
}
`, name)
	return writeNew(filepath.Join(dir, "package.json"), func(w io.Writer) error { _, err := io.WriteString(w, body); return err })
}

func writeNew(path string, write func(io.Writer) error) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = errors.Join(write(f), f.Close())
	if err != nil {
		os.Remove(path)
	}
	return err
}

func readRegular(root *os.Root, name string, limit int64) ([]byte, error) {
	st, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("%s 必须是大小不超过 %d 字节的普通文件", name, limit)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s 太大", name)
	}
	return data, err
}

type Snapshot struct {
	Name, Version, Revision string
	Contributions           *pkg.Contributions
}

// ReadDev only consumes inline data, never sidecars, assets or scripts.
// Re-read the exact bytes on each poll, including same-size edits.
func ReadDev(dir string, env pkg.Env) (*Snapshot, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := readRegular(root, "package.json", maxManifest)
	if err != nil {
		return nil, err
	}
	var p pkg.Package
	if err = json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	if a := p.Alcove; a != nil && a.Contributes != nil {
		if len(a.Contributes.Pages) > 0 {
			return nil, errors.New("插件网页会运行代码，只能从已签名的插件包安装，不能用未签名的开发目录加载")
		}
		for _, e := range a.Contributes.Editors {
			if e.Entry != "" {
				return nil, errors.New("网页编辑器会运行代码，只能从已签名的插件包安装，不能用未签名的开发目录加载")
			}
		}
	}
	if issues := p.Check(env); len(issues) > 0 {
		return nil, errors.New(issues[0].String())
	}
	a := p.Alcove
	if a.Contributes == nil || len(a.Sidecar)+len(a.Capabilities)+len(a.MCP)+len(a.Previews)+len(a.SkillDirs)+len(a.Requires)+len(a.UI)+len(a.Profiles) > 0 || a.Assistant || a.Avatar != "" || p.Dsh.Bundle != nil {
		return nil, errors.New("未签名开发目录只允许内联声明式贡献，不可请求宿主权限或执行代码")
	}
	return &Snapshot{p.Name, p.Version, fmt.Sprintf("%x", sha256.Sum256(data)), a.Contributes}, nil
}

// Pack produces reproducible npm archives, without invoking npm or Git
// hooks. Output must be outside the source tree and must not exist.
func Pack(dir, out string, env pkg.Env) (*pkg.Package, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return nil, err
	}
	if rel, e := filepath.Rel(dir, out); e == nil && filepath.IsLocal(rel) {
		return nil, errors.New("输出文件必须在插件目录外")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if _, err = readRegular(root, "package.json", maxManifest); err != nil {
		return nil, err
	}
	err = writeNew(out, func(w io.Writer) error {
		gz := gzip.NewWriter(w)
		tw := tar.NewWriter(gz)
		budget, count := int64(128<<20), 0
		seen := map[string]bool{}
		walkErr := fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil || path == "." {
				return err
			}
			name := d.Name()
			if strings.EqualFold(name, ".git") {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if name == ".DS_Store" || name == "Thumbs.db" || path == "alcove.sig" {
				return nil
			}
			if !pkg.ValidSegment(name) || seen[strings.ToLower(path)] || len(seen) >= 8192 {
				return fmt.Errorf("路径无效、重复或条目过多：%s", path)
			}
			seen[strings.ToLower(path)] = true
			if d.IsDir() {
				return nil
			}
			if name == ".env" || strings.HasPrefix(name, ".env.") || name == ".npmrc" || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key") {
				return fmt.Errorf("请先移出可能含凭据的文件：%s", path)
			}
			st, err := d.Info()
			if err != nil {
				return err
			}
			count++
			budget -= st.Size()
			if !st.Mode().IsRegular() || budget < 0 || count > 4096 {
				return fmt.Errorf("不支持链接、特殊文件或超过限制的包：%s", path)
			}
			f, err := root.Open(filepath.FromSlash(path))
			if err != nil {
				return err
			}
			defer f.Close()
			mode := int64(0644)
			if st.Mode()&0111 != 0 {
				mode = 0755
			}
			if err = tw.WriteHeader(&tar.Header{Name: "package/" + path, Size: st.Size(), Mode: mode}); err != nil {
				return err
			}
			_, err = io.CopyN(tw, f, st.Size())
			return err
		})
		return errors.Join(walkErr, tw.Close(), gz.Close())
	})
	if err != nil {
		return nil, err
	}
	p, err := Validate(out, env)
	if err != nil {
		os.Remove(out)
	}
	return p, err
}

func Validate(tgz string, env pkg.Env) (*pkg.Package, error) {
	p, err := pkg.Inspect(tgz)
	if err != nil {
		return nil, err
	}
	if issues := p.Check(env); len(issues) > 0 {
		return nil, errors.New(issues[0].String())
	}
	if missing := p.MissingFiles(""); len(missing) > 0 {
		return nil, fmt.Errorf("清单里声明的文件不在包内：%s", strings.Join(missing, "、"))
	}
	if _, err = p.Requirements(); err != nil {
		return nil, err
	}
	return p, nil
}
