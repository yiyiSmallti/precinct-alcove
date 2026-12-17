package speech

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ModelStateStatus describes a local model's installation state.
type ModelStateStatus string

const (
	ModelNotDownloaded ModelStateStatus = "not-downloaded"
	ModelDownloading   ModelStateStatus = "downloading"
	ModelVerifying     ModelStateStatus = "verifying"
	ModelReady         ModelStateStatus = "ready"
	ModelError         ModelStateStatus = "error"
)

// ModelStatus is the live status of one local catalog model.
type ModelStatus struct {
	Spec       ModelSpec
	Status     ModelStateStatus
	Downloaded int64  // bytes written so far while downloading
	Total      int64  // expected total bytes
	Error      string // last failure reason
	Path       string // on-disk file path when Ready
}

// Progress returns 0..100 completion percentage.
func (s ModelStatus) Progress() int {
	total := s.Total
	if total <= 0 {
		total = s.Spec.SizeBytes
	}
	if total <= 0 || s.Downloaded <= 0 {
		return 0
	}
	p := int((s.Downloaded * 100) / total)
	if p > 100 {
		return 100
	}
	return p
}

// Downloader manages on-demand local whisper.cpp model downloads, SHA-256
// verification, atomic installation, and deletion.
type Downloader struct {
	ModelsDir     string
	Catalog       []ModelSpec
	Client        *http.Client
	AllowLoopback bool // allow http://127.0.0.1 or ::1 in tests

	mu     sync.Mutex
	active map[string]*activeDownload
	errs   map[string]string
}

type activeDownload struct {
	cancel     context.CancelFunc
	status     ModelStateStatus
	downloaded int64
	total      int64
}

// NewDownloader creates a model downloader backed by modelsDir.
func NewDownloader(modelsDir string, client *http.Client) *Downloader {
	if client == nil {
		client = &http.Client{Timeout: 0} // streaming download; per-request idle/context guards cancel
	}
	return &Downloader{
		ModelsDir: modelsDir,
		Catalog:   Catalog,
		Client:    client,
		active:    map[string]*activeDownload{},
		errs:      map[string]string{},
	}
}

// ListStatuses returns the current status of every model in the catalog.
func (d *Downloader) ListStatuses() []ModelStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]ModelStatus, 0, len(d.Catalog))
	for _, spec := range d.Catalog {
		out = append(out, d.statusLocked(spec))
	}
	return out
}

// Status returns the current status of a single model ID.
func (d *Downloader) Status(id string) (ModelStatus, bool) {
	spec, ok := d.specByID(id)
	if !ok {
		return ModelStatus{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.statusLocked(spec), true
}

func (d *Downloader) specByID(id string) (ModelSpec, bool) {
	for _, m := range d.Catalog {
		if m.ID == id {
			return m, true
		}
	}
	return ModelSpec{}, false
}

func (d *Downloader) statusLocked(spec ModelSpec) ModelStatus {
	st := ModelStatus{
		Spec:   spec,
		Status: ModelNotDownloaded,
		Total:  spec.SizeBytes,
	}
	if act, ok := d.active[spec.ID]; ok {
		st.Status = act.status
		st.Downloaded = act.downloaded
		if act.total > 0 {
			st.Total = act.total
		}
		return st
	}
	p := ModelPath(d.ModelsDir, spec)
	if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
		st.Status = ModelReady
		st.Downloaded = info.Size()
		st.Total = info.Size()
		st.Path = p
		return st
	}
	if errMsg := d.errs[spec.ID]; errMsg != "" {
		st.Status = ModelError
		st.Error = errMsg
	}
	return st
}

// Download fetches model id into ModelsDir, supports HTTP Range resume on
// partial files, verifies the full SHA-256 digest, and atomically moves it
// into place. onProgress (optional) is invoked on progress/state changes.
func (d *Downloader) Download(ctx context.Context, id string, onProgress func(ModelStatus)) error {
	spec, ok := d.specByID(id)
	if !ok {
		return fmt.Errorf("未找到语音模型 %q", id)
	}
	if err := d.validateURL(spec.URL); err != nil {
		return err
	}
	if err := os.MkdirAll(d.ModelsDir, 0o755); err != nil {
		return fmt.Errorf("创建模型目录失败：%w", err)
	}

	dlCtx, cancel := context.WithCancel(ctx)
	d.mu.Lock()
	if _, busy := d.active[id]; busy {
		d.mu.Unlock()
		cancel()
		return errors.New("该模型正在下载中")
	}
	delete(d.errs, id)
	act := &activeDownload{cancel: cancel, status: ModelDownloading, total: spec.SizeBytes}
	d.active[id] = act
	d.mu.Unlock()

	defer func() {
		cancel()
		d.mu.Lock()
		delete(d.active, id)
		d.mu.Unlock()
	}()

	notify := func() {
		if onProgress == nil {
			return
		}
		d.mu.Lock()
		st := d.statusLocked(spec)
		d.mu.Unlock()
		onProgress(st)
	}
	notify()

	finalPath := ModelPath(d.ModelsDir, spec)
	partPath := finalPath + ".partial"

	err := d.downloadWithResume(dlCtx, spec, partPath, act, notify)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			_ = os.Remove(partPath)
		} else {
			d.mu.Lock()
			d.errs[id] = err.Error()
			d.mu.Unlock()
		}
		notify()
		return err
	}

	// Verify full SHA-256 before moving into place.
	d.mu.Lock()
	act.status = ModelVerifying
	d.mu.Unlock()
	notify()

	gotHash, gotSize, err := hashFileSHA256(partPath)
	if err != nil {
		_ = os.Remove(partPath)
		d.mu.Lock()
		d.errs[id] = "校验模型文件失败：" + err.Error()
		d.mu.Unlock()
		notify()
		return err
	}
	if spec.SizeBytes > 0 && gotSize != spec.SizeBytes {
		_ = os.Remove(partPath)
		err = fmt.Errorf("模型文件大小不匹配（期望 %d 字节，实际 %d 字节），已丢弃", spec.SizeBytes, gotSize)
		d.mu.Lock()
		d.errs[id] = err.Error()
		d.mu.Unlock()
		notify()
		return err
	}
	if want := strings.ToLower(strings.TrimSpace(spec.SHA256)); want != "" && gotHash != want {
		_ = os.Remove(partPath)
		err = fmt.Errorf("模型 SHA-256 校验失败（文件可能损坏或被篡改），已丢弃")
		d.mu.Lock()
		d.errs[id] = err.Error()
		d.mu.Unlock()
		notify()
		return err
	}

	if err := replaceFile(partPath, finalPath); err != nil {
		_ = os.Remove(partPath)
		d.mu.Lock()
		d.errs[id] = "保存模型文件失败：" + err.Error()
		d.mu.Unlock()
		notify()
		return err
	}

	d.mu.Lock()
	delete(d.active, id)
	delete(d.errs, id)
	st := d.statusLocked(spec)
	d.mu.Unlock()
	if onProgress != nil {
		onProgress(st)
	}
	return nil
}

// Cancel aborts an in-progress download for id.
func (d *Downloader) Cancel(id string) {
	d.mu.Lock()
	act := d.active[id]
	d.mu.Unlock()
	if act != nil {
		act.cancel()
	}
}

// Delete removes the installed model file (and any partial staging file) for id.
func (d *Downloader) Delete(id string) error {
	spec, ok := d.specByID(id)
	if !ok {
		return fmt.Errorf("未找到语音模型 %q", id)
	}
	d.Cancel(id)
	p := ModelPath(d.ModelsDir, spec)
	_ = os.Remove(p + ".partial")
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除模型失败：%w", err)
	}
	d.mu.Lock()
	delete(d.errs, id)
	d.mu.Unlock()
	return nil
}

func (d *Downloader) validateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("模型下载地址无效：%w", err)
	}
	if u.Scheme == "https" {
		return nil
	}
	if d.AllowLoopback && u.Scheme == "http" {
		h := u.Hostname()
		if h == "127.0.0.1" || h == "::1" || h == "localhost" {
			return nil
		}
	}
	return fmt.Errorf("拒绝非 HTTPS 的模型下载地址：%s", u.Scheme)
}

func (d *Downloader) httpClient() *http.Client {
	base := d.Client
	if base == nil {
		base = &http.Client{}
	}
	cp := *base
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("模型下载重定向次数过多")
		}
		return d.validateURL(req.URL.String())
	}
	return &cp
}

func (d *Downloader) downloadWithResume(ctx context.Context, spec ModelSpec, partPath string, act *activeDownload, notify func()) error {
	client := d.httpClient()
	backoff := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	noProgress := 0

	for attempt := 0; attempt < 16; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var offset int64
		if info, err := os.Stat(partPath); err == nil && !info.IsDir() {
			offset = info.Size()
			if spec.SizeBytes > 0 && offset > spec.SizeBytes {
				_ = os.Remove(partPath)
				offset = 0
			}
			if spec.SizeBytes > 0 && offset == spec.SizeBytes {
				d.mu.Lock()
				act.downloaded = offset
				d.mu.Unlock()
				notify()
				return nil
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
		if err != nil {
			return err
		}
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}

		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			noProgress++
			if noProgress >= len(backoff)+1 {
				return fmt.Errorf("下载模型失败：%w", err)
			}
			if !sleepCtx(ctx, backoff[min(noProgress-1, len(backoff)-1)]) {
				return ctx.Err()
			}
			continue
		}

		// Handle HTTP status and range validation.
		var openFlags int
		switch resp.StatusCode {
		case http.StatusOK:
			offset = 0
			openFlags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		case http.StatusPartialContent:
			if offset == 0 || !validContentRange(resp.Header.Get("Content-Range"), offset) {
				resp.Body.Close()
				_ = os.Remove(partPath)
				continue
			}
			openFlags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
		case http.StatusRequestedRangeNotSatisfiable:
			resp.Body.Close()
			_ = os.Remove(partPath)
			continue
		default:
			code := resp.StatusCode
			resp.Body.Close()
			if code >= 500 || code == http.StatusTooManyRequests {
				noProgress++
				if noProgress >= len(backoff)+1 {
					return fmt.Errorf("下载服务器返回状态码 %d", code)
				}
				if !sleepCtx(ctx, backoff[min(noProgress-1, len(backoff)-1)]) {
					return ctx.Err()
				}
				continue
			}
			return fmt.Errorf("下载模型失败（HTTP %d）", code)
		}

		if total := expectedTotal(resp, offset, spec.SizeBytes); total > 0 {
			d.mu.Lock()
			act.total = total
			act.downloaded = offset
			d.mu.Unlock()
		}

		f, err := os.OpenFile(partPath, openFlags, 0o600)
		if err != nil {
			resp.Body.Close()
			return err
		}

		written, copyErr := d.copyProgress(ctx, f, resp.Body, offset, act, notify)
		closeErr := f.Close()
		resp.Body.Close()
		if copyErr == nil && closeErr != nil {
			copyErr = closeErr
		}
		if copyErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if written > 0 {
			noProgress = 0
		} else {
			noProgress++
			if noProgress >= len(backoff)+1 {
				return fmt.Errorf("下载中断：%w", copyErr)
			}
			if !sleepCtx(ctx, backoff[min(noProgress-1, len(backoff)-1)]) {
				return ctx.Err()
			}
		}
	}
	return errors.New("下载重试次数过多，请检查网络后重试")
}

func (d *Downloader) copyProgress(ctx context.Context, dst io.Writer, src io.Reader, startOffset int64, act *activeDownload, notify func()) (int64, error) {
	buf := make([]byte, 64*1024)
	var written int64
	lastPct := -1
	lastNotify := time.Now()

	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			wn, werr := dst.Write(buf[:n])
			written += int64(wn)
			if werr != nil {
				return written, werr
			}
			if wn != n {
				return written, io.ErrShortWrite
			}
			cur := startOffset + written
			d.mu.Lock()
			act.downloaded = cur
			total := act.total
			d.mu.Unlock()

			pct := 0
			if total > 0 {
				pct = int((cur * 100) / total)
			}
			if pct != lastPct || time.Since(lastNotify) >= 250*time.Millisecond {
				lastPct = pct
				lastNotify = time.Now()
				notify()
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				notify()
				return written, nil
			}
			return written, rerr
		}
	}
}

func validContentRange(header string, wantStart int64) bool {
	// Format: "bytes <start>-<end>/<total>"
	if !strings.HasPrefix(header, "bytes ") {
		return false
	}
	rest := strings.TrimPrefix(header, "bytes ")
	dash := strings.IndexByte(rest, '-')
	if dash <= 0 {
		return false
	}
	start, err := strconv.ParseInt(rest[:dash], 10, 64)
	return err == nil && start == wantStart
}

func expectedTotal(resp *http.Response, offset, specSize int64) int64 {
	if resp.ContentLength > 0 {
		return offset + resp.ContentLength
	}
	return specSize
}

func hashFileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func replaceFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// Windows does not always overwrite an existing file in os.Rename.
	_ = os.Remove(dst)
	return os.Rename(src, dst)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// VerifyInstalled checks an already-installed model file against its catalog SHA-256.
func VerifyInstalled(modelsDir string, spec ModelSpec) error {
	p := ModelPath(modelsDir, spec)
	got, size, err := hashFileSHA256(p)
	if err != nil {
		return err
	}
	if spec.SizeBytes > 0 && size != spec.SizeBytes {
		return fmt.Errorf("文件大小不匹配（期望 %d，实际 %d）", spec.SizeBytes, size)
	}
	if want := strings.ToLower(strings.TrimSpace(spec.SHA256)); want != "" && got != want {
		return errors.New("SHA-256 哈希校验失败")
	}
	return nil
}

// ModelsDirFor returns the speech models subdirectory under root.
func ModelsDirFor(speechRoot string) string {
	return filepath.Join(speechRoot, "models")
}
