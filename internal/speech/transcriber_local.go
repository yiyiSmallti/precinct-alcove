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
	"time"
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
	// Keep is how long the model stays loaded after a recording; 0 loads it
	// each time, below 0 keeps it until UnloadModel.
	Keep time.Duration
}

// whisperNames are the names whisper.cpp's command goes by. "whisper" is not
// among them: that is OpenAI's Python program, which takes other options.
var whisperNames = []string{"whisper-cli", "whisper-cpp"}

// FindWhisperBinary locates whisper.cpp's command: the one the user named,
// the one Alcove downloaded, else one installed on the computer.
func FindWhisperBinary(explicit, speechRoot string) (string, error) {
	if p := strings.TrimSpace(explicit); p != "" {
		if isFile(p) {
			return p, nil
		}
		return "", fmt.Errorf("指定的 whisper.cpp 程序不存在：%s", p)
	}
	if speechRoot != "" {
		if p := EnginePath(speechRoot); isFile(p) {
			return p, nil
		}
	}
	for _, n := range whisperNames {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	// An app opened from Finder has a PATH without Homebrew's folders.
	if runtime.GOOS == "darwin" {
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			for _, n := range whisperNames {
				if p := filepath.Join(dir, n); isFile(p) {
					return p, nil
				}
			}
		}
	}
	return "", ErrNoEngine
}

// ErrNoEngine means whisper.cpp's command is not on this computer.
var ErrNoEngine = errors.New("这台电脑上还没有 whisper.cpp 程序，请在语音设置里安装")

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

// Transcribe writes the PCM audio to a temporary WAV file, invokes whisper-cli,
// and returns the cleaned transcript text.
func (l *LocalTranscriber) Transcribe(ctx context.Context, req TranscribeRequest) (string, error) {
	if err := ValidateAudio(req.PCM); err != nil {
		return "", err
	}
	if !isFile(l.ModelPath) {
		return "", errors.New("本机语音模型还没有下载，请在语音设置里下载")
	}
	bin, err := FindWhisperBinary(l.WhisperBin, l.SpeechRoot)
	if err != nil {
		return "", err
	}

	if server := WhisperServer(bin); l.Keep != 0 && server != "" {
		text, err := l.transcribeResident(ctx, server, req)
		if err == nil || ctx.Err() != nil {
			return text, err
		}
		// The command below still works when the server does not.
		UnloadModel()
	}

	wavPath, err := writeRecording(recordingsDir(l.SpeechRoot), req.PCM)
	if err != nil {
		return "", err
	}
	defer os.Remove(wavPath)

	cmd := exec.CommandContext(ctx, bin, l.args(wavPath, req)...)
	// whisper.cpp reads its arguments in the system's code page on Windows,
	// where a path through a Chinese user name breaks: it runs in Alcove's
	// speech folder, and the paths it gets are relative to it.
	cmd.Dir = l.SpeechRoot
	cmd.WaitDelay = 2 * time.Second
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
		if runtime.GOOS == "windows" && strings.Contains(err.Error(), "0xc0000135") {
			msg = "缺少 Microsoft Visual C++ 运行库，请安装后重试"
		}
		return "", fmt.Errorf("本机语音识别失败：%s", clip(msg, 240))
	}
	return cleanWhisperOutput(stdout.String()), nil
}

// rel is p as whisper.cpp gets it, run in the speech folder.
func (l *LocalTranscriber) rel(p string) string {
	if r, err := filepath.Rel(l.SpeechRoot, p); err == nil && filepath.IsLocal(r) {
		return r
	}
	return p
}

func (l *LocalTranscriber) threads() int {
	if l.Threads > 0 {
		return l.Threads
	}
	return defaultThreads()
}

// args are whisper-cli's options for one recording.
func (l *LocalTranscriber) args(wavPath string, req TranscribeRequest) []string {
	lang := strings.ToLower(strings.TrimSpace(req.Language))
	if lang == "" {
		lang = "auto" // left out, whisper-cli takes the speech for English
	}
	args := []string{"-m", l.rel(l.ModelPath), "-f", l.rel(wavPath), "-l", lang, "-t", strconv.Itoa(l.threads()), "-nt", "-np"}
	if prompt := BuildWhisperPrompt(promptTerms(req.Terms)); prompt != "" {
		args = append(args, "--prompt", prompt)
	}
	if !l.UseGPU {
		args = append(args, "-ng")
	}
	return args
}

// promptTerms are the terms whisper-cli can take as an argument here: on
// Windows it reads anything beyond ASCII wrongly. The terms left out are
// still spelled right afterwards (ApplyVocabulary).
func promptTerms(terms []Term) []Term {
	if runtime.GOOS != "windows" {
		return terms
	}
	return asciiTerms(terms)
}

func asciiTerms(terms []Term) []Term {
	var out []Term
	for _, t := range terms {
		if strings.IndexFunc(t.Term, func(r rune) bool { return r > 126 }) < 0 {
			out = append(out, t)
		}
	}
	return out
}

// recordingMaxAge is when a recording left behind by a crash is deleted.
const recordingMaxAge = time.Hour

func recordingsDir(speechRoot string) string { return filepath.Join(speechRoot, "tmp") }

// SweepRecordings deletes the recordings a crash left under speechRoot.
func SweepRecordings(speechRoot string) { sweepRecordings(recordingsDir(speechRoot)) }

func sweepRecordings(dir string) {
	old, _ := filepath.Glob(filepath.Join(dir, "rec-*.wav"))
	for _, p := range old {
		if info, err := os.Stat(p); err == nil && time.Since(info.ModTime()) > recordingMaxAge {
			os.Remove(p)
		}
	}
}

// writeRecording keeps the recording in dir, which only the user can read,
// for whisper-cli to read; the caller deletes it.
func writeRecording(dir string, pcm []int16) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建临时音频文件失败：%w", err)
	}
	sweepRecordings(dir)
	f, err := os.CreateTemp(dir, "rec-*.wav")
	if err != nil {
		return "", fmt.Errorf("创建临时音频文件失败：%w", err)
	}
	_, err = f.Write(EncodeWAV(pcm, SampleRate))
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(f.Name())
		return "", fmt.Errorf("写入临时音频失败：%w", err)
	}
	return f.Name(), nil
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
	out := ""
	for line := range strings.SplitSeq(s, "\n") {
		// Segments join as words do: no space between Chinese ones.
		out = AppendTranscript(out, line)
	}
	return out
}
