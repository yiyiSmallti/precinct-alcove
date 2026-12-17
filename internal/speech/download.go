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

	// Idle is how long a transfer may bring nothing before it is tried
	// again; 0 is a minute.
	Idle time.Duration

	mu       sync.Mutex
	active   map[string]*activeDownload
	errs     map[string]string
	verified map[string]fileMark // files whose digest was checked, by model
}

// fileMark is a file as it was when its digest was checked.
type fileMark struct {
	size int64
	mod  time.Time
}

func markOf(info os.FileInfo) fileMark { return fileMark{info.Size(), info.ModTime()} }

type activeDownload struct {
	cancel     context.CancelFunc
	done       chan struct{} // closed once the download has let go of its files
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
		verified:  map[string]fileMark{},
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
	info, err := os.Stat(p)
	if err == nil && info.Mode().IsRegular() {
		st.Path = p
		// A file cut short or replaced is not the model, however it got so;
		// Verify reads the digest before the model is used.
		if errMsg := d.errs[spec.ID]; info.Size() == spec.SizeBytes && errMsg == "" {
			st.Status, st.Downloaded = ModelReady, info.Size()
			return st
		}
		st.Status, st.Error = ModelError, orText(d.errs[spec.ID], errDamaged.Error())
		return st
	}
	if errMsg := d.errs[spec.ID]; errMsg != "" {
		st.Status = ModelError
		st.Error = errMsg
	}
	return st
}

// errDamaged is an installed file that is not what the catalog says.
var errDamaged = errors.New("模型文件不完整或已损坏，请重新下载")

// Download fetches model id into ModelsDir, resuming a partial file, checks
// its size and SHA-256, and only then puts it in place. An installed model
// stays as it is until the new file replaces it. onProgress (optional) is
// called as the state changes.
func (d *Downloader) Download(ctx context.Context, id string, onProgress func(ModelStatus)) error {
	spec, ok := d.specByID(id)
	if !ok {
		return fmt.Errorf("未找到语音模型 %q", id)
	}
	if err := d.validateURL(spec.URL); err != nil {
		return err
	}
	if err := os.MkdirAll(d.ModelsDir, 0o700); err != nil {
		return fmt.Errorf("创建模型目录失败：%w", err)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	act := &activeDownload{cancel: cancel, done: make(chan struct{}), status: ModelDownloading, total: spec.SizeBytes}
	d.mu.Lock()
	if _, busy := d.active[id]; busy {
		d.mu.Unlock()
		return errors.New("该模型正在下载中")
	}
	delete(d.errs, id)
	d.active[id] = act
	d.mu.Unlock()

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
	err := d.fetch(ctx, spec, act, notify)

	d.mu.Lock()
	delete(d.active, id)
	if err != nil && !errors.Is(err, context.Canceled) {
		d.errs[id] = err.Error()
	}
	d.mu.Unlock()
	close(act.done)
	notify()
	return err
}

func (d *Downloader) fetch(ctx context.Context, spec ModelSpec, act *activeDownload, notify func()) error {
	finalPath := ModelPath(d.ModelsDir, spec)
	partPath := finalPath + ".partial"
	if err := d.downloadWithResume(ctx, spec, partPath, act, notify); err != nil {
		if errors.Is(err, context.Canceled) {
			_ = os.Remove(partPath)
		}
		return err
	}

	d.mu.Lock()
	act.status = ModelVerifying
	d.mu.Unlock()
	notify()
	if err := checkFile(ctx, partPath, spec); err != nil {
		_ = os.Remove(partPath)
		if errors.Is(err, errDamaged) {
			return errors.New("下载的文件没有通过 SHA-256 校验（可能损坏或被篡改），已丢弃")
		}
		return err
	}
	info, err := os.Stat(partPath)
	if err != nil {
		return err
	}

	// Cancel takes the same lock: a download is either cancelled before this
	// point or installed.
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		_ = os.Remove(partPath)
		return err
	}
	if err := os.Rename(partPath, finalPath); err != nil {
		return fmt.Errorf("保存模型文件失败：%w", err)
	}
	d.verified[spec.ID] = markOf(info)
	return nil
}

// Verify is the path of installed model id once its size and SHA-256 are
// what the catalog says. The digest is read again only after the file changed.
func (d *Downloader) Verify(ctx context.Context, id string) (string, error) {
	spec, ok := d.specByID(id)
	if !ok {
		return "", fmt.Errorf("未找到语音模型 %q", id)
	}
	p := ModelPath(d.ModelsDir, spec)
	info, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("本机语音模型还没有下载，请在语音设置里下载")
	} else if err != nil {
		return "", err
	}
	d.mu.Lock()
	known := d.verified[id] == markOf(info)
	d.mu.Unlock()
	if known {
		return p, nil
	}
	err = checkFile(ctx, p, spec)
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case errors.Is(err, errDamaged):
		d.errs[id] = err.Error()
		return "", err
	case err != nil:
		return "", err
	}
	delete(d.errs, id)
	d.verified[id] = markOf(info)
	return p, nil
}

// Cancel aborts an in-progress download for id, whatever it is at.
func (d *Downloader) Cancel(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if act := d.active[id]; act != nil {
		act.cancel()
	}
}

// Delete removes the installed model file (and any partial staging file) for id.
func (d *Downloader) Delete(id string) error {
	spec, ok := d.specByID(id)
	if !ok {
		return fmt.Errorf("未找到语音模型 %q", id)
	}
	d.mu.Lock()
	act := d.active[id]
	d.mu.Unlock()
	if act != nil {
		act.cancel()
		<-act.done
	}
	p := ModelPath(d.ModelsDir, spec)
	_ = os.Remove(p + ".partial")
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除模型失败：%w", err)
	}
	d.mu.Lock()
	delete(d.errs, id)
	delete(d.verified, id)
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

		// One attempt ends when nothing has come for a while, and the next
		// goes on from what it brought.
		tctx, stop := context.WithCancel(ctx)
		idle := time.AfterFunc(d.idle(), stop)
		release := func() { idle.Stop(); stop() }
		req, err := http.NewRequestWithContext(tctx, http.MethodGet, spec.URL, nil)
		if err != nil {
			release()
			return err
		}
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}

		resp, err := client.Do(req)
		if err != nil {
			release()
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
				release()
				_ = os.Remove(partPath)
				continue
			}
			openFlags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
		case http.StatusRequestedRangeNotSatisfiable:
			resp.Body.Close()
			release()
			_ = os.Remove(partPath)
			continue
		default:
			code := resp.StatusCode
			resp.Body.Close()
			release()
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
			release()
			return err
		}

		written, copyErr := d.copyProgress(tctx, f, &idleReader{resp.Body, idle, d.idle()}, offset, spec.SizeBytes, act, notify)
		closeErr := f.Close()
		resp.Body.Close()
		release()
		if copyErr == nil && closeErr != nil {
			copyErr = closeErr
		}
		if copyErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(copyErr, errTooLong) {
			_ = os.Remove(partPath)
			return copyErr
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

func (d *Downloader) copyProgress(ctx context.Context, dst io.Writer, src io.Reader, startOffset, size int64, act *activeDownload, notify func()) (int64, error) {
	buf := make([]byte, 64*1024)
	var written int64
	lastPct := -1
	lastNotify := time.Now()

	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		n, rerr := src.Read(buf)
		if startOffset+written+int64(n) > size {
			return written, errTooLong
		}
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

// errTooLong is an answer with more bytes than the model has.
var errTooLong = errors.New("下载的文件比模型应有的大小还大，已丢弃")

// idleReader puts off its timer with every read that brings something.
type idleReader struct {
	io.Reader
	timer *time.Timer
	wait  time.Duration
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.timer.Reset(r.wait)
	}
	return n, err
}

func (d *Downloader) idle() time.Duration {
	if d.Idle > 0 {
		return d.Idle
	}
	return time.Minute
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

// checkFile is nil when the file at path is the one spec names: its size and
// its SHA-256.
func checkFile(ctx context.Context, path string, spec ModelSpec) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return err
	} else if info.Size() != spec.SizeBytes {
		return errDamaged
	}
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), spec.SHA256) {
		return errDamaged
	}
	return nil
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

// ModelsDirFor returns the speech models subdirectory under root.
func ModelsDirFor(speechRoot string) string {
	return filepath.Join(speechRoot, "models")
}
