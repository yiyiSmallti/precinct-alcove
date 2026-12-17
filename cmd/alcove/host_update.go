package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/hostlink"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
)

// updateFromRelease is `alcove --host update`: it looks up the newest
// published host package and, with yes, puts its program and runtime in the
// place of this one's. The desktop builds carry their own updater.
func updateFromRelease(ctx context.Context, exe string, yes bool) error {
	if runtime.GOOS != "linux" {
		return errors.New("macOS 和 Windows 请在 Alcove 窗口的「设置」里更新，或用 update <新可执行文件> <SHA256> --yes")
	}
	data, err := hostCommandData()
	if err != nil {
		return err
	}
	var st app.Settings
	if err = fsutil.ReadJSON(paths.Layout{Root: data}.Settings(), &st); err != nil {
		return err
	}
	cache, err := os.MkdirTemp(filepath.Dir(exe), ".alcove-download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(cache)
	return updateFrom(ctx, hostlink.LatestRelease(st.UpdateSource, cache), exe, yes, checkHostBuild, func() error { return restartHost(ctx, data) })
}

func updateFrom(ctx context.Context, rel hostlink.Releases, exe string, yes bool, check func(string) error, restart func() error) error {
	asset, err := rel.Find(ctx, runtime.GOOS+"-"+runtime.GOARCH, "")
	if err != nil {
		return err
	}
	// A mirror left behind, or one offering an old signed package, must not
	// take the host back.
	if newer, err := newerVersion(asset.Version, Version); err != nil {
		return err
	} else if !newer {
		fmt.Printf("已是最新版本 %s\n", Version)
		return nil
	}
	if !yes {
		fmt.Printf("当前 %s，已发布 %s。执行 alcove --host update --yes 更新\n", Version, asset.Version)
		return nil
	}
	fmt.Printf("正在下载 %s…\n", asset.Name)
	pkg, err := rel.Download(ctx, asset)
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	stage, err := os.MkdirTemp(dir, ".alcove-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = extractPackage(pkg, stage); err != nil {
		return err
	}
	if err = check(filepath.Join(stage, "alcove")); err != nil {
		return err
	}
	if err = swapFiles([][2]string{
		{filepath.Join(stage, "runtime"), filepath.Join(dir, "runtime")},
		{filepath.Join(stage, "alcove"), exe},
	}); err != nil {
		return err
	}
	fmt.Printf("已更新到 %s，原文件备份为同目录的 *.bak-*\n", asset.Version)
	return restart()
}

func newerVersion(a, b string) (bool, error) {
	va, err := semver.NewVersion(a)
	if err != nil {
		return false, err
	}
	vb, err := semver.NewVersion(b)
	return err == nil && va.GreaterThan(vb), err
}

// extractPackage unpacks a host package: plain files and folders only, all
// inside dir.
func extractPackage(path, dir string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(filepath.FromSlash(h.Name))
		if !filepath.IsLocal(name) {
			return fmt.Errorf("安装包里有越界路径 %q", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err = root.MkdirAll(name, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err = root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
				return err
			}
			out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, os.FileMode(h.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			if err = errors.Join(err, out.Close()); err != nil {
				return err
			}
		default:
			return fmt.Errorf("安装包里有不支持的条目 %q", h.Name)
		}
	}
}

// swapFiles moves each {new, current} into place, the current one aside as a
// backup, or leaves everything as it was. Older backups go once all is well.
func swapFiles(moves [][2]string) (err error) {
	suffix := fmt.Sprintf(".bak-%d", time.Now().UnixNano())
	var undo []func() error
	defer func() {
		if err == nil {
			return
		}
		for _, f := range slices.Backward(undo) {
			err = errors.Join(err, f())
		}
	}()
	for _, m := range moves {
		next, cur := m[0], m[1]
		if _, e := os.Lstat(next); e != nil {
			return e
		}
		if _, e := os.Lstat(cur); e == nil {
			if err = os.Rename(cur, cur+suffix); err != nil {
				return err
			}
			undo = append(undo, func() error { return os.Rename(cur+suffix, cur) })
		}
		if err = os.Rename(next, cur); err != nil {
			return err
		}
		undo = append(undo, func() error { return os.Rename(cur, next) })
	}
	for _, m := range moves {
		old, _ := filepath.Glob(m[1] + ".bak-*")
		for _, p := range old {
			if p != m[1]+suffix {
				os.RemoveAll(p)
			}
		}
	}
	return nil
}

// restartHost makes a service run the new version at once when no task would
// be interrupted; any other host takes it at its next start.
func restartHost(ctx context.Context, data string) error {
	if _, ok := hostEndpointExists(data); !ok {
		return nil
	}
	if installed, _ := hostServiceState(); !installed {
		fmt.Println("重新启动正在运行的宿主后生效")
		return nil
	}
	if err := stopHost(ctx, data, "stop"); err != nil {
		fmt.Printf("新版本在宿主下次启动时生效：%v\n", err)
		return nil
	}
	fmt.Println("宿主服务正在用新版本重新启动")
	return nil
}

// stopHost asks the host to end and waits until it let go of its data.
func stopHost(ctx context.Context, data, action string) error {
	ask, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ep, _ := hostEndpointExists(data)
	before, _ := os.ReadFile(ep)
	if _, err := app.HostControl(ask, data, action, ""); err != nil || action == "stop-check" {
		return err
	}
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		now, err := os.ReadFile(ep)
		if err == nil && !bytes.Equal(now, before) {
			return nil // a service manager started the next one already
		}
		if err != nil {
			if unlock, err := lockHost(data); err == nil {
				unlock()
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return errors.New("宿主还没有停下，请稍后再看 alcove --host status")
}

// updateHost stages a verified replacement of the program alone beside it.
// It never restarts a host with work in flight.
func updateHost(exe, src, want string) error {
	if hash, err := hex.DecodeString(want); err != nil || len(hash) != sha256.Size {
		return errors.New("请输入新可执行文件的 SHA256")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.CreateTemp(filepath.Dir(exe), ".alcove-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), in)
	if err != nil {
		return err
	}
	if n == 0 || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want) {
		return errors.New("SHA256 校验失败，保留原版本")
	}
	if runtime.GOOS != "windows" {
		if err = f.Chmod(0755); err != nil {
			return err
		}
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = checkHostBuild(f.Name()); err != nil {
		return err
	}
	if err = swapFiles([][2]string{{f.Name(), exe}}); err != nil {
		return err
	}
	fmt.Println("已更新，宿主下次启动生效。原文件备份为同目录的 *.bak-*")
	return nil
}

// A checksum for the release archive is not a checksum for an executable.
// Reject an archive, unrelated program or wrong platform before replacement.
func checkHostBuild(path string) error {
	info, err := buildinfo.ReadFile(path)
	if err != nil || info.Path != "github.com/yiyiSmallti/precinct-alcove/cmd/alcove" {
		return errors.New("请选择解压后的 Alcove 可执行文件")
	}
	settings := map[string]string{}
	for _, kv := range info.Settings {
		settings[kv.Key] = kv.Value
	}
	if settings["GOOS"] != runtime.GOOS || settings["GOARCH"] != runtime.GOARCH {
		return fmt.Errorf("当前主机需要 %s-%s 版本", runtime.GOOS, runtime.GOARCH)
	}
	return nil
}
