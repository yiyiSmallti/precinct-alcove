package hostlink

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Releases finds the Linux host packages published with each version of
// Alcove. Each is checked against the release's SHA256SUMS, and its line there
// against the package's signature.
type Releases struct {
	// Base is the folder holding SHA256SUMS and the packages.
	Base string
	// Dir keeps downloaded packages.
	Dir string
	// Key verifies packages; nil is the key of Alcove's updates.
	Key ed25519.PublicKey
}

const releasePage = "https://github.com/yiyiSmallti/precinct-alcove/releases"

// VersionReleases is the release of one version, LatestRelease the newest;
// mirror, the 更新源 setting, replaces either when set.
func VersionReleases(mirror, version, dir string) Releases {
	return releases(mirror, releasePage+"/download/v"+version, dir)
}
func LatestRelease(mirror, dir string) Releases {
	return releases(mirror, releasePage+"/latest/download", dir)
}

func releases(mirror, base, dir string) Releases {
	if mirror = strings.TrimSpace(mirror); mirror != "" {
		base = mirror
	}
	return Releases{Base: strings.TrimSuffix(base, "/"), Dir: dir}
}

// Asset is a package of a release.
type Asset struct {
	Version string
	Name    string
	Sum     string
}

// A version becomes part of a file name: nothing but these.
var versionText = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+(-[0-9A-Za-z.-]+)?$`)

func (r Releases) get(ctx context.Context, name string) (io.ReadCloser, error) {
	u, err := url.Parse(r.Base + "/" + name)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")) {
		return nil, errors.New("下载地址须为 https")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s：%s", name, resp.Status)
	}
	return resp.Body, nil
}

// Find looks up and authenticates the package of a platform ("linux-amd64"); version "" takes
// whichever the release holds.
func (r Releases) Find(ctx context.Context, platform, version string) (Asset, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, err := r.get(ctx, "SHA256SUMS")
	if err != nil {
		return Asset{}, err
	}
	defer body.Close()
	scanner := bufio.NewScanner(io.LimitReader(body, 1<<20))
	for scanner.Scan() {
		f := strings.Fields(scanner.Text())
		if len(f) != 2 {
			continue
		}
		name := strings.TrimPrefix(f[1], "*")
		v, ok := strings.CutPrefix(name, "alcove-host-")
		if !ok {
			continue
		}
		if v, ok = strings.CutSuffix(v, "-"+platform+".tar.gz"); !ok || !versionText.MatchString(v) || version != "" && v != version {
			continue
		}
		if sum, err := hex.DecodeString(f[0]); err != nil || len(sum) != sha256.Size {
			return Asset{}, errors.New("SHA256SUMS 格式不对")
		}
		a := Asset{Version: v, Name: name, Sum: strings.ToLower(f[0])}
		signature, err := r.get(ctx, name+".sig")
		if err != nil {
			return Asset{}, fmt.Errorf("没有拿到宿主包的签名：%w", err)
		}
		defer signature.Close()
		b, err := io.ReadAll(io.LimitReader(signature, 4096))
		if err != nil {
			return Asset{}, err
		}
		return a, r.verify(a, string(b))
	}
	if err := scanner.Err(); err != nil {
		return Asset{}, err
	}
	return Asset{}, fmt.Errorf("这个版本没有 %s 宿主包", platform)
}

// Download returns the package's file in Dir, fetched unless an intact copy
// is already there.
func (r Releases) Download(ctx context.Context, a Asset) (string, error) {
	path := filepath.Join(r.Dir, a.Name)
	if sum, err := fileSum(path); err == nil && sum == a.Sum {
		return path, nil
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return "", err
	}
	// Bounded by standing still, not by the size of the file.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(time.Minute, cancel)
	defer idle.Stop()
	body, err := r.get(ctx, a.Name)
	if err != nil {
		return "", err
	}
	defer body.Close()
	f, err := os.CreateTemp(r.Dir, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(progressWriter{io.MultiWriter(f, h), func() { idle.Reset(time.Minute) }}, body); err != nil {
		return "", err
	}
	if hex.EncodeToString(h.Sum(nil)) != a.Sum {
		return "", errors.New("SHA256 校验失败，已丢弃下载的文件")
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	// Only the package in use is kept.
	if old, _ := filepath.Glob(filepath.Join(r.Dir, "alcove-host-*.tar.gz")); len(old) > 0 {
		arch := a.Name[strings.LastIndex(a.Name, "-linux-"):]
		for _, p := range old {
			if strings.HasSuffix(p, arch) {
				os.Remove(p)
			}
		}
	}
	return path, os.Rename(f.Name(), path)
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
