package speech

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// engineVersion is the whisper.cpp release Alcove downloads on Windows.
const engineVersion = "b5907"

// engineFor is whisper.cpp's own command-line build for a platform: the zip
// on its GitHub release, with the size and SHA-256 GitHub states for it. The
// project publishes none for macOS, where Homebrew has it.
func engineFor(goos, goarch string) (ModelSpec, bool) {
	spec := ModelSpec{ID: "whisper-cpp", Name: "whisper.cpp " + engineVersion, License: "MIT"}
	base := "https://github.com/ggml-org/whisper.cpp/releases/download/" + engineVersion + "/"
	switch goos + "/" + goarch {
	case "windows/amd64":
		spec.Filename, spec.SizeBytes = "whisper-bin-x64.zip", 9168428
		spec.SHA256 = "ecca07b277d943e9b9f4712856a144b857271a6b333104e511e1988e80db582b"
	case "windows/arm64":
		spec.Filename, spec.SizeBytes = "whisper-bin-win-cpu-arm64.zip", 4379517
		spec.SHA256 = "4e522946827dcbc517d3cd7ee8d6cfe760e8143076924ac8513622694aa3ccfd"
	default:
		return ModelSpec{}, false
	}
	spec.URL = base + spec.Filename
	return spec, true
}

// EngineSpec is the whisper.cpp program Alcove can download here; false where
// it cannot.
func EngineSpec() (ModelSpec, bool) { return engineFor(runtime.GOOS, runtime.GOARCH) }

// EnginePath is where the downloaded whisper-cli is kept under speechRoot.
func EnginePath(speechRoot string) string {
	return filepath.Join(speechRoot, "bin", engineVersion, "whisper-cli.exe")
}

// InstallEngine downloads whisper.cpp's command, verifies the archive and
// unpacks it under speechRoot. onProgress is called as the download goes.
func InstallEngine(ctx context.Context, speechRoot string, client *http.Client, onProgress func(ModelStatus)) error {
	spec, ok := EngineSpec()
	if !ok {
		return errors.New("这个系统上请自行安装 whisper.cpp")
	}
	d := NewDownloader(filepath.Join(speechRoot, "bin"), client)
	d.Catalog = []ModelSpec{spec}
	return installEngine(ctx, speechRoot, d, spec, onProgress)
}

func installEngine(ctx context.Context, speechRoot string, d *Downloader, spec ModelSpec, onProgress func(ModelStatus)) error {
	if err := d.Download(ctx, spec.ID, onProgress); err != nil {
		return err
	}
	archive := ModelPath(d.ModelsDir, spec)
	defer os.Remove(archive)
	dest := filepath.Dir(EnginePath(speechRoot))
	tmp, err := os.MkdirTemp(d.ModelsDir, "unpack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := unpackEngine(archive, tmp); err != nil {
		return fmt.Errorf("解压 whisper.cpp 失败：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.RemoveAll(dest); err != nil {
		return fmt.Errorf("替换旧的 whisper.cpp 失败：%w", err)
	}
	return os.Rename(tmp, dest)
}

// maxEngineFile bounds one unpacked file.
const maxEngineFile = 64 << 20

// unpackEngine takes whisper-cli, whisper-server and the libraries it loads out of the
// release's zip, by their base names, and leaves the other tools.
func unpackEngine(archive, dir string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	found := false
	for _, f := range z.File {
		name := strings.ToLower(path.Base(f.Name))
		lib := strings.HasSuffix(name, ".dll") && (strings.HasPrefix(name, "ggml") || name == "whisper.dll" || strings.HasPrefix(name, "libomp"))
		if name != "whisper-cli.exe" && name != "whisper-server.exe" && !lib || !f.Mode().IsRegular() {
			continue
		}
		if err := unpackFile(f, filepath.Join(dir, name)); err != nil {
			return err
		}
		found = found || name == "whisper-cli.exe"
	}
	if !found {
		return errors.New("压缩包里没有 whisper-cli")
	}
	return nil
}

func unpackFile(f *zip.File, to string) error {
	if f.UncompressedSize64 > maxEngineFile {
		return fmt.Errorf("%s 太大", f.Name)
	}
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(in, maxEngineFile))
	return errors.Join(err, out.Close())
}
