//go:build darwin && !cgo

package speech

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const darwinSwiftHelperSource = `import AVFoundation
import Foundation

let args = CommandLine.arguments
let mode = args.count > 1 ? args[1] : "--record"

switch mode {
case "--permission":
    switch AVCaptureDevice.authorizationStatus(for: .audio) {
    case .authorized: print("authorized")
    case .denied: print("denied")
    case .restricted: print("restricted")
    case .notDetermined: print("not-determined")
    @unknown default: print("unknown")
    }
case "--request":
    let sem = DispatchSemaphore(value: 0)
    var ok = false
    AVCaptureDevice.requestAccess(for: .audio) { granted in
        ok = granted
        sem.signal()
    }
    _ = sem.wait(timeout: .now() + 60)
    print(ok ? "granted" : "denied")
case "--devices":
    var types: [AVCaptureDevice.DeviceType] = [.microphone, .external]
    let sess = AVCaptureDevice.DiscoverySession(deviceTypes: types, mediaType: .audio, position: .unspecified)
    for d in sess.devices {
        let uid = d.uniqueID.replacingOccurrences(of: "\t", with: " ").replacingOccurrences(of: "\n", with: " ")
        let name = d.localizedName.replacingOccurrences(of: "\t", with: " ").replacingOccurrences(of: "\n", with: " ")
        print("\(uid)\t\(name)")
    }
default:
    let engine = AVAudioEngine()
    let input = engine.inputNode
    let hwFmt = input.outputFormat(forBus: 0)
    guard let dstFmt = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000, channels: 1, interleaved: true),
          let conv = AVAudioConverter(from: hwFmt, to: dstFmt) else {
        fputs("无法初始化音频转换器\n", stderr)
        exit(1)
    }
    let outHandle = FileHandle.standardOutput
    input.installTap(onBus: 0, bufferSize: 2048, format: hwFmt) { buf, _ in
        let ratio = 16000.0 / hwFmt.sampleRate
        let cap = AVAudioFrameCount(Double(buf.frameLength) * ratio) + 64
        guard let outBuf = AVAudioPCMBuffer(pcmFormat: dstFmt, frameCapacity: cap) else { return }
        var used = false
        var err: NSError?
        conv.convert(to: outBuf, error: &err) { _, status in
            if used {
                status.pointee = .noDataNow
                return nil
            }
            used = true
            status.pointee = .haveData
            return buf
        }
        if err == nil, outBuf.frameLength > 0, let ptr = outBuf.int16ChannelData?[0] {
            let data = Data(bytes: ptr, count: Int(outBuf.frameLength) * 2)
            outHandle.write(data)
        }
    }
    do {
        try engine.start()
    } catch {
        fputs("启动麦克风失败：\(error.localizedDescription)\n", stderr)
        exit(1)
    }
    // Wait until stdin closes, then stop gracefully.
    _ = FileHandle.standardInput.readDataToEndOfFile()
    Thread.sleep(forTimeInterval: 0.2)
    input.removeTap(onBus: 0)
    engine.stop()
}
`

type darwinHelperRecorder struct {
	speechRoot string
	mu         sync.Mutex
	binPath    string
}

// NewPlatformRecorder compiles and uses the native macOS Swift AVFoundation helper
// when built without CGO.
func NewPlatformRecorder(speechRoot string) Recorder {
	return &darwinHelperRecorder{speechRoot: speechRoot}
}

func (r *darwinHelperRecorder) ensureHelper(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.binPath != "" {
		if info, err := os.Stat(r.binPath); err == nil && !info.IsDir() {
			return r.binPath, nil
		}
	}
	dir := filepath.Join(r.speechRoot, "bin")
	if r.speechRoot == "" {
		dir = filepath.Join(os.TempDir(), "alcove-speech-bin")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(darwinSwiftHelperSource))
	tag := hex.EncodeToString(sum[:6])
	bin := filepath.Join(dir, "alcove-audio-helper-"+tag)
	if info, err := os.Stat(bin); err == nil && !info.IsDir() {
		r.binPath = bin
		return bin, nil
	}
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		return "", errors.New("未找到 macOS 录音助手编译工具（swiftc），请使用 CGO 构建 Alcove 或安装 Xcode Command Line Tools")
	}
	srcPath := bin + ".swift"
	if err := os.WriteFile(srcPath, []byte(darwinSwiftHelperSource), 0o600); err != nil {
		return "", err
	}
	defer os.Remove(srcPath)
	tmpBin := bin + ".tmp"
	cmd := exec.CommandContext(ctx, swiftc, "-O", "-o", tmpBin, srcPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmpBin)
		return "", fmt.Errorf("编译 macOS 录音助手失败：%s", strings.TrimSpace(stderr.String()))
	}
	if err := replaceFile(tmpBin, bin); err != nil {
		_ = os.Remove(tmpBin)
		return "", err
	}
	r.binPath = bin
	return bin, nil
}

func (r *darwinHelperRecorder) Permission() PermissionStatus {
	bin, err := r.ensureHelper(context.Background())
	if err != nil {
		return PermissionUnknown
	}
	out, err := exec.Command(bin, "--permission").Output()
	if err != nil {
		return PermissionUnknown
	}
	switch strings.TrimSpace(string(out)) {
	case "authorized":
		return PermissionAuthorized
	case "denied":
		return PermissionDenied
	case "restricted":
		return PermissionRestricted
	case "not-determined":
		return PermissionNotAsked
	default:
		return PermissionUnknown
	}
}

func (r *darwinHelperRecorder) RequestPermission(ctx context.Context) (bool, error) {
	bin, err := r.ensureHelper(ctx)
	if err != nil {
		return false, err
	}
	out, err := exec.CommandContext(ctx, bin, "--request").Output()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "granted", nil
}

func (r *darwinHelperRecorder) Devices() ([]AudioDevice, error) {
	bin, err := r.ensureHelper(context.Background())
	if err != nil {
		return nil, err
	}
	out, err := exec.Command(bin, "--devices").Output()
	if err != nil {
		return nil, err
	}
	var devs []AudioDevice
	for _, line := range strings.Split(string(out), "\n") {
		uid, name, ok := strings.Cut(line, "\t")
		if ok && uid != "" {
			devs = append(devs, AudioDevice{ID: uid, Name: name})
		}
	}
	return devs, nil
}

func (r *darwinHelperRecorder) Start(ctx context.Context, _ string, onLevel func(LevelSnapshot), onLimit func()) (CaptureSession, error) {
	bin, err := r.ensureHelper(ctx)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, "--record")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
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
	return &procCaptureSession{cmd: cmd, stdin: stdin, col: col, done: done, stderr: &stderr}, nil
}

type procCaptureSession struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	col    *pcmCollector
	done   chan struct{}
	stderr *bytes.Buffer
	closed bool
}

func (s *procCaptureSession) Stop() ([]int16, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return s.col.Take(), nil
	}
	s.closed = true
	s.mu.Unlock()

	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
	}
	_ = s.cmd.Wait()
	return s.col.Take(), nil
}

func (s *procCaptureSession) Cancel() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	s.col.Cancel()
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	_ = s.cmd.Wait()
}
