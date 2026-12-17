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
	"net/url"
	"regexp"
	"strings"
	"time"
)

// NormalizeTranscriptionEndpoint normalizes a user-provided OpenAI-compatible
// base URL or full /audio/transcriptions URL. It rejects non-HTTP(S) schemes
// and URLs with embedded credentials.
func NormalizeTranscriptionEndpoint(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = DefaultOpenAIBaseURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("接口地址无效：%w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("接口地址必须以 http:// 或 https:// 开头")
	}
	if u.Host == "" {
		return "", errors.New("接口地址缺少主机名")
	}
	if u.User != nil {
		return "", errors.New("请不要在接口地址中内嵌用户名或密码，请使用下方的 API 密钥栏")
	}
	u.RawQuery = ""
	u.Fragment = ""
	path := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(path, "/audio/transcriptions") {
		path += "/audio/transcriptions"
	}
	u.Path = path
	return u.String(), nil
}

// OpenAITranscriber calls an OpenAI-compatible /audio/transcriptions endpoint.
type OpenAITranscriber struct {
	BaseURL string
	Model   string
	APIKey  string
	Client  *http.Client
}

// VerifyEndpoint checks whether the endpoint accepts credentials (mirrors Orca's
// save-time check: rejects 401/404/405, allows 400 or unreachable offline hosts).
func VerifyEndpoint(ctx context.Context, baseURL, apiKey string, client *http.Client) error {
	endpoint, err := NormalizeTranscriptionEndpoint(baseURL)
	if err != nil {
		return err
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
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
	resp, err := client.Do(req)
	if err != nil {
		// Allow saving when offline or local server is not running yet.
		return nil
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("API 密钥无效或无权访问该接口（HTTP 401/403）")
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return fmt.Errorf("未找到转写接口 %s（HTTP %d），请检查接口地址", endpoint, resp.StatusCode)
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

	client := o.Client
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("语音转写请求失败：%s", RedactSecret(err.Error(), o.APIKey))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("读取转写响应失败：%w", err)
	}

	var parsed struct {
		Text  string `json:"text"`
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
		if len(msg) > 220 {
			msg = msg[:220] + "…"
		}
		msg = RedactSecret(msg, o.APIKey)
		if msg == "" {
			return "", fmt.Errorf("语音转写失败（HTTP %d）", resp.StatusCode)
		}
		return "", fmt.Errorf("语音转写失败（HTTP %d）：%s", resp.StatusCode, msg)
	}

	return strings.TrimSpace(parsed.Text), nil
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
