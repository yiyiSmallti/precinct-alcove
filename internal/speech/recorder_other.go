//go:build !darwin && !windows

package speech

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"time"
)

type otherRecorder struct{}

// NewPlatformRecorder uses arecord / rec / ffmpeg on non-macOS, non-Windows hosts.
func NewPlatformRecorder(_ string) Recorder { return &otherRecorder{} }

func (r *otherRecorder) Permission() PermissionStatus { return PermissionAuthorized }
func (r *otherRecorder) RequestPermission(_ context.Context) (bool, error) {
	return true, nil
}
func (r *otherRecorder) Devices() ([]AudioDevice, error) { return nil, nil }

func (r *otherRecorder) Start(_ context.Context, _ string, onLevel func(LevelSnapshot), onLimit func()) (CaptureSession, error) {
	var cmd *exec.Cmd
	switch {
	case hasBin("arecord"):
		cmd = exec.Command("arecord", "-q", "-f", "S16_LE", "-r", "16000", "-c", "1", "-t", "raw")
	case hasBin("rec"):
		cmd = exec.Command("rec", "-q", "-t", "raw", "-b", "16", "-e", "signed-integer", "-r", "16000", "-c", "1", "-")
	default:
		return nil, errors.New("当前系统未找到录音工具（arecord 或 sox/rec）")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	col := newPCMCollector(onLevel, onLimit)
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 3200)
		var carry []byte
		for {
			n, rerr := stdout.Read(buf)
			if n > 0 {
				data := append(carry, buf[:n]...)
				even := len(data) &^ 1
				if even > 0 {
					col.Push(DecodePCM16LE(data[:even]))
				}
				carry = append(carry[:0], data[even:]...)
			}
			if rerr != nil {
				return
			}
		}
	}()
	return &otherSession{cmd: cmd, col: col, done: done}, nil
}

func hasBin(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

type otherSession struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	col    *pcmCollector
	done   chan struct{}
	closed bool
}

func (s *otherSession) Stop() ([]int16, error) {
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return s.col.Take(), nil
	}
	s.closed = true
	s.mu.Unlock()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	select {
	case <-s.done:
	case <-time.After(time.Second):
	}
	_ = s.cmd.Wait()
	return s.col.Take(), nil
}

func (s *otherSession) Cancel() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	s.col.Cancel()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	<-s.done
	_ = s.cmd.Wait()
}
