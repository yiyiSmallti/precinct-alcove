package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"regexp"
	"strings"
	"time"
)

// NormalizeTranscriptionEndpoint is the transcription address of a base URL
// the user typed, which may be the full /audio/transcriptions address. Two
// base URLs are the same service when this is the same.
func NormalizeTranscriptionEndpoint(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		raw = DefaultOpenAIBaseURL
	}
	u, err := serviceURL(raw)
	if err != nil {
		return "", err
	}
	u.Host = strings.ToLower(u.Host)
	u.RawFragment, u.Fragment = "", ""
	path := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(path, "/audio/transcriptions") {
		path += "/audio/transcriptions"
	}
	u.Path, u.RawPath = path, ""
	return u.String(), nil
}

// OpenAITranscriber calls an OpenAI-compatible /audio/transcriptions endpoint.
type OpenAITranscriber struct {
	BaseURL string
	Model   string
	APIKey  string
	Client  *http.Client
}

// VerifyEndpoint checks that endpoint takes apiKey before it is saved, with
// an empty form the service refuses before transcribing anything. Wrong keys
// and wrong addresses are errors; a service that cannot be reached now is not.
func VerifyEndpoint(ctx context.Context, baseURL, apiKey string, client *http.Client) error {
	endpoint, err := NormalizeTranscriptionEndpoint(baseURL)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if k := strings.TrimSpace(apiKey); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	resp, err := guarded(client).Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		// Offline, or a local server that is not running yet.
		return nil
	}
	defer resp.Body.Close()
	if err := redirected(resp); err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		if strings.TrimSpace(apiKey) == "" {
			return errors.New("这个接口需要 API 密钥")
		}
		return errors.New("接口不接受这个 API 密钥")
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return fmt.Errorf("%s 没有转写接口（HTTP %d），请检查接口地址", endpoint, resp.StatusCode)
	}
	return nil
}

var gptTranscribeModelRe = regexp.MustCompile(`^gpt-(?:live-)?transcribe`)

// Transcribe encodes req.PCM as an in-memory 16 kHz mono WAV and uploads it via
// multipart/form-data to the OpenAI-compatible transcription endpoint.
func (o *OpenAITranscriber) Transcribe(ctx context.Context, req TranscribeRequest) (string, error) {
	if err := ValidateAudio(req.PCM); err != nil {
		return "", err
	}
	endpoint, err := NormalizeTranscriptionEndpoint(o.BaseURL)
	if err != nil {
		return "", err
	}
	model := strings.TrimSpace(o.Model)
	if model == "" {
		model = DefaultOpenAIModel
	}

	wav := EncodeWAV(req.PCM, SampleRate)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	_ = mw.WriteField("model", model)
	if lang := strings.TrimSpace(strings.ToLower(req.Language)); lang != "" && lang != "auto" {
		if gptTranscribeModelRe.MatchString(model) {
			_ = mw.WriteField("languages[]", lang)
		} else {
			_ = mw.WriteField("language", lang)
		}
	}
	if prompt := BuildWhisperPrompt(req.Terms); prompt != "" {
		_ = mw.WriteField("prompt", prompt)
	}

	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="dictation.wav"`)
	hdr.Set("Content-Type", "audio/wav")
	part, err := mw.CreatePart(hdr)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(wav); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	// Timeout scales with audio size: 30s response budget + ~1 Mbit/s upload allowance.
	timeout := 30*time.Second + time.Duration(len(wav)/125)*time.Millisecond
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(tctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", mw.FormDataContentType())
	if k := strings.TrimSpace(o.APIKey); k != "" {
		httpReq.Header.Set("Authorization", "Bearer "+k)
	}

	resp, err := guarded(o.Client).Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if tctx.Err() != nil {
			return "", errors.New("语音转写超时，请检查网络后重试")
		}
		return "", fmt.Errorf("语音转写请求失败：%s", RedactSecret(err.Error(), o.APIKey))
	}
	defer resp.Body.Close()
	if err := redirected(resp); err != nil {
		return "", err
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("读取转写响应失败：%w", err)
	}

	var parsed struct {
		Text  *string `json:"text"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &parsed)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := ""
		if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
			msg = parsed.Error.Message
		} else if len(raw) > 0 {
			msg = strings.TrimSpace(string(raw))
		}
		// Redacted before it is cut: half a key is still part of a key.
		msg = clip(RedactSecret(msg, o.APIKey), 200)
		if msg == "" {
			return "", fmt.Errorf("语音转写失败（HTTP %d）", resp.StatusCode)
		}
		return "", fmt.Errorf("语音转写失败（HTTP %d）：%s", resp.StatusCode, msg)
	}

	if parsed.Text == nil {
		return "", errors.New("语音转写接口的回答里没有文字，请检查接口地址和模型")
	}
	return strings.TrimSpace(*parsed.Text), nil
}

// clip cuts s to n characters.
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

var (
	skTokenRe     = regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{8,}\b`)
	bearerTokenRe = regexp.MustCompile(`(?i)\bBearer\s+\S+`)
)

// RedactSecret scrubs API keys and bearer tokens from error strings.
func RedactSecret(msg, apiKey string) string {
	s := skTokenRe.ReplaceAllString(msg, "sk-***")
	s = bearerTokenRe.ReplaceAllString(s, "Bearer ***")
	if k := strings.TrimSpace(apiKey); len(k) >= 8 {
		s = strings.ReplaceAll(s, k, "***")
	}
	return s
}
