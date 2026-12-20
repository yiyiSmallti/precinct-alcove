package speech

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A model kept loaded: whisper.cpp's own server runs on this computer's
// loopback address, so the next dictation skips loading the model.

// WhisperServer is the server next to whisper.cpp's command bin, "" when
// that install has none.
func WhisperServer(bin string) string {
	name := "whisper-server"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if p := filepath.Join(filepath.Dir(bin), name); bin != "" && isFile(p) {
		return p
	}
	return ""
}

type residentModel struct {
	key    string
	url    string
	cancel context.CancelFunc
	exited chan struct{}
	idle   *time.Timer
	uses   int
}

var resident struct {
	mu   sync.Mutex
	run  *residentModel
	load sync.Mutex // one load at a time
}

// residentLoad bounds how long a large model may take to load.
const residentLoad = 60 * time.Second

// UnloadModel frees the model kept loaded, if there is one.
func UnloadModel() {
	resident.mu.Lock()
	r := resident.run
	resident.run = nil
	resident.mu.Unlock()
	r.stop()
}

func (r *residentModel) stop() {
	if r == nil {
		return
	}
	if r.idle != nil {
		r.idle.Stop()
	}
	r.cancel()
	<-r.exited
}

func (r *residentModel) alive() bool {
	select {
	case <-r.exited:
		return false
	default:
		return true
	}
}

// residentFor is the server with this model loaded, started when it is not
// running, and marked in use until done is called.
func (l *LocalTranscriber) residentFor(ctx context.Context, server string) (r *residentModel, done func(), err error) {
	resident.load.Lock()
	defer resident.load.Unlock()
	key := fmt.Sprint(server, "\x00", l.ModelPath, "\x00", l.UseGPU)
	resident.mu.Lock()
	r = resident.run
	resident.mu.Unlock()
	if r == nil || r.key != key || !r.alive() {
		UnloadModel()
		if r, err = l.startResident(ctx, server, key); err != nil {
			return nil, nil, err
		}
		resident.mu.Lock()
		resident.run = r
		resident.mu.Unlock()
	}
	resident.mu.Lock()
	r.uses++
	if r.idle != nil {
		r.idle.Stop()
	}
	resident.mu.Unlock()
	return r, func() {
		resident.mu.Lock()
		defer resident.mu.Unlock()
		if r.uses--; r.uses > 0 || l.Keep < 0 || resident.run != r {
			return
		}
		r.idle = time.AfterFunc(l.Keep, func() {
			resident.mu.Lock()
			free := resident.run == r && r.uses == 0
			if free {
				resident.run = nil
			}
			resident.mu.Unlock()
			if free {
				r.stop()
			}
		})
	}, nil
}

func (l *LocalTranscriber) startResident(ctx context.Context, server, key string) (*residentModel, error) {
	// The server takes no port of its own choosing: find a free one for it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr := ln.Addr().(*net.TCPAddr)
	ln.Close()
	args := []string{"-m", l.rel(l.ModelPath), "--host", "127.0.0.1", "--port", strconv.Itoa(addr.Port), "-t", strconv.Itoa(l.threads())}
	if !l.UseGPU {
		args = append(args, "-ng")
	}
	run, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(run, server, args...)
	cmd.Dir = l.SpeechRoot
	cmd.WaitDelay = 2 * time.Second
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	r := &residentModel{key: key, url: "http://" + addr.String(), cancel: cancel, exited: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(r.exited) }()
	wait, stop := context.WithTimeout(ctx, residentLoad)
	defer stop()
	for {
		if c, err := net.DialTimeout("tcp", addr.String(), time.Second); err == nil {
			c.Close()
			return r, nil
		}
		select {
		case <-r.exited:
			cancel()
			return nil, errors.New("whisper-server 启动后退出")
		case <-wait.Done():
			r.stop()
			return nil, wait.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// residentClient never goes through a proxy: the server is on this computer.
var residentClient = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

func (l *LocalTranscriber) transcribeResident(ctx context.Context, server string, req TranscribeRequest) (string, error) {
	r, done, err := l.residentFor(ctx, server)
	if err != nil {
		return "", err
	}
	defer done()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	f, _ := w.CreateFormFile("file", "rec.wav")
	_, _ = f.Write(EncodeWAV(req.PCM, SampleRate))
	lang := strings.ToLower(strings.TrimSpace(req.Language))
	if lang == "" {
		lang = "auto"
	}
	for k, v := range map[string]string{"language": lang, "response_format": "text", "prompt": BuildWhisperPrompt(req.Terms)} {
		if v != "" {
			_ = w.WriteField(k, v)
		}
	}
	w.Close()
	q, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url+"/inference", &body)
	if err != nil {
		return "", err
	}
	q.Header.Set("Content-Type", w.FormDataContentType())
	res, err := residentClient.Do(q)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	text, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("本机语音识别失败：%s", clip(strings.TrimSpace(string(text)), 240))
	}
	return cleanWhisperOutput(string(text)), nil
}
