package speech

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// TranscribeRequest carries the audio and recognition parameters.
type TranscribeRequest struct {
	PCM      []int16
	Language string // "auto" or ISO-639-1 / "yue"
	Terms    []Term
}

// LocalTranscriber invokes whisper.cpp CLI (whisper-cli) against a locally
// downloaded GGML model file.
type LocalTranscriber struct {
	ModelPath  string
	WhisperBin string // optional explicit path; auto-discovered when empty
	SpeechRoot string // optional <dataDir>/speech for bundled bin lookup
	UseGPU     bool
	Threads    int
}

// FindWhisperBinary locates a whisper.cpp CLI binary on the host.
func FindWhisperBinary(explicit, speechRoot string) (string, error) {
	if p := strings.TrimSpace(explicit); p != "" {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
		return "", fmt.Errorf("指定的 whisper.cpp 程序不存在：%s", p)
	}
	names := []string{"whisper-cli", "whisper-cpp", "whisper"}
	if runtime.GOOS == "windows" {
		names = []string{"whisper-cli.exe", "whisper-cpp.exe", "whisper.exe"}
	}
	if speechRoot != "" {
		for _, n := range names {
			cand := filepath.Join(speechRoot, "bin", n)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand, nil
			}
		}
	}
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	// Check common macOS Homebrew locations when GUI apps run with minimal PATH.
	if runtime.GOOS == "darwin" {
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			for _, n := range names {
				cand := filepath.Join(dir, n)
				if info, err := os.Stat(cand); err == nil && !info.IsDir() {
					return cand, nil
				}
			}
		}
	}
	return "", errors.New("未找到本地 whisper.cpp 程序（whisper-cli）。请先安装 whisper-cpp（例如 macOS 运行 brew install whisper-cpp），或在语音设置中指定路径 / 改用 OpenAI 兼容接口")
}

// Transcribe writes the PCM audio to a temporary WAV file, invokes whisper-cli,
// and returns the cleaned transcript text.
func (l *LocalTranscriber) Transcribe(ctx context.Context, req TranscribeRequest) (string, error) {
	if err := ValidateAudio(req.PCM); err != nil {
		return "", err
	}
	if strings.TrimSpace(l.ModelPath) == "" {
		return "", errors.New("尚未下载或选择本地语音模型")
	}
	if info, err := os.Stat(l.ModelPath); err != nil || info.IsDir() || info.Size() == 0 {
		return "", errors.New("本地语音模型文件不存在，请先下载模型")
	}
	bin, err := FindWhisperBinary(l.WhisperBin, l.SpeechRoot)
	if err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp("", "alcove-speech-*.wav")
	if err != nil {
		return "", fmt.Errorf("创建临时音频文件失败：%w", err)
	}
	wavPath := tmp.Name()
	defer os.Remove(wavPath)

	if _, err := tmp.Write(EncodeWAV(req.PCM, SampleRate)); err != nil {
		tmp.Close()
		return "", fmt.Errorf("写入临时音频失败：%w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	threads := l.Threads
	if threads <= 0 {
		threads = defaultThreads()
	}

	args := []string{
		"-m", l.ModelPath,
		"-f", wavPath,
		"--no-timestamps",
		"-t", strconv.Itoa(threads),
	}
	if lang := strings.TrimSpace(strings.ToLower(req.Language)); lang != "" && lang != "auto" {
		args = append(args, "-l", lang)
	}
	if prompt := BuildWhisperPrompt(req.Terms); prompt != "" {
		args = append(args, "--prompt", prompt)
	}
	if !l.UseGPU {
		args = append(args, "-ng")
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	hideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if len(msg) > 240 {
			msg = msg[:240] + "…"
		}
		return "", fmt.Errorf("本地语音识别失败：%s", msg)
	}

	return cleanWhisperOutput(stdout.String()), nil
}

func defaultThreads() int {
	n := runtime.NumCPU()
	t := n / 2
	if t < 4 {
		t = 4
	}
	if t > 8 {
		t = 8
	}
	if t > n && n > 0 {
		t = n
	}
	if t < 1 {
		t = 1
	}
	return t
}

var (
	whisperTimestampRe = regexp.MustCompile(`(?m)^\s*\[\d{2}:\d{2}:\d{2}\.\d{3}\s*-->\s*\d{2}:\d{2}:\d{2}\.\d{3}\]\s*`)
	whisperBlankRe     = regexp.MustCompile(`(?i)\[(?:BLANK_AUDIO|SILENCE|MUSIC|NOISE|INAUDIBLE)\]|\((?:music|silence|applause|laughter)\)`)
)

func cleanWhisperOutput(raw string) string {
	s := whisperTimestampRe.ReplaceAllString(raw, "")
	s = whisperBlankRe.ReplaceAllString(s, "")
	lines := strings.Split(s, "\n")
	var kept []string
	for _, line := range lines {
		if t := strings.TrimSpace(line); t != "" {
			kept = append(kept, t)
		}
	}
	return strings.TrimSpace(strings.Join(kept, " "))
}
