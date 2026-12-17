package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
)

// speechHost holds lazy-initialized voice dictation services owned by App.
type speechHost struct {
	mu         sync.Mutex
	downloader *speech.Downloader
	recorder   speech.Recorder
	httpClient *http.Client
}

// SpeechDownloader returns the App's whisper.cpp model downloader.
func (a *App) SpeechDownloader() *speech.Downloader {
	a.speech.mu.Lock()
	defer a.speech.mu.Unlock()
	if a.speech.downloader == nil {
		a.speech.downloader = speech.NewDownloader(speech.ModelsDirFor(a.Layout.SpeechDir()), a.speech.httpClient)
	}
	return a.speech.downloader
}

// SpeechRecorder returns the platform-native microphone recorder.
func (a *App) SpeechRecorder() speech.Recorder {
	a.speech.mu.Lock()
	defer a.speech.mu.Unlock()
	if a.speech.recorder == nil {
		a.speech.recorder = speech.NewPlatformRecorder(a.Layout.SpeechDir())
	}
	return a.speech.recorder
}

// SetSpeechRecorder overrides the platform recorder (used by tests).
func (a *App) SetSpeechRecorder(r speech.Recorder) {
	a.speech.mu.Lock()
	a.speech.recorder = r
	a.speech.mu.Unlock()
}

// SetSpeechHTTPClient overrides the HTTP client used by speech requests (used by tests).
func (a *App) SetSpeechHTTPClient(c *http.Client) {
	a.speech.mu.Lock()
	a.speech.httpClient = c
	if a.speech.downloader != nil {
		a.speech.downloader.Client = c
	}
	a.speech.mu.Unlock()
}

// SpeechKeySet reports whether an API key is stored for OpenAI-compatible speech.
func (a *App) SpeechKeySet() bool {
	if a == nil || a.Creds == nil {
		return false
	}
	k, err := a.Creds.SpeechKey()
	return err == nil && strings.TrimSpace(k) != ""
}

// SetSpeechKey stores or clears the OpenAI-compatible speech API key in SecretStore.
func (a *App) SetSpeechKey(key string) error {
	if a == nil || a.Creds == nil {
		return errors.New("凭据存储不可用")
	}
	return a.Creds.SetSpeechKey(key)
}

// VerifySpeechEndpoint checks connectivity and credentials of an OpenAI-compatible
// transcription endpoint before saving.
func (a *App) VerifySpeechEndpoint(ctx context.Context, baseURL, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" && a.Creds != nil {
		if saved, err := a.Creds.SpeechKey(); err == nil {
			key = saved
		}
	}
	a.speech.mu.Lock()
	client := a.speech.httpClient
	a.speech.mu.Unlock()
	return speech.VerifyEndpoint(ctx, baseURL, key, client)
}

// ResolveSpeechCleanupEndpoint resolves the user's configured Alcove model
// credential for optional AI dictation cleanup. Returns the endpoint, a human
// service label (for consent / UI), and any configuration error.
func (a *App) ResolveSpeechCleanupEndpoint(cfg speech.AICleanupConfig) (*speech.CleanupEndpoint, string, error) {
	if a == nil || a.Creds == nil {
		return nil, "", errors.New("未找到模型凭据存储")
	}
	creds, err := a.Creds.List()
	if err != nil {
		return nil, "", err
	}
	if len(creds) == 0 {
		return nil, "", errors.New("请先在「设置 → 模型服务」添加一个模型服务")
	}

	var chosen *credentials.Credential
	targetID := strings.TrimSpace(cfg.CredentialID)
	if targetID == "" {
		if st, err := a.Settings(); err == nil {
			targetID = st.DefaultCredential
		}
	}
	if targetID != "" {
		for i := range creds {
			if creds[i].ID == targetID {
				chosen = &creds[i]
				break
			}
		}
	}
	if chosen == nil {
		chosen = &creds[0]
	}

	ep, label, err := a.credentialToCleanupEndpoint(*chosen, cfg.Model)
	if err != nil {
		return nil, label, err
	}
	return ep, label, nil
}

func (a *App) credentialToCleanupEndpoint(cr credentials.Credential, modelOverride string) (*speech.CleanupEndpoint, string, error) {
	label := cr.Label
	if label == "" {
		label = cr.Provider
	}
	model := strings.TrimSpace(modelOverride)
	if model == "" {
		model = credentials.ModelOf(cr)
	}
	if model == "" {
		return nil, label, fmt.Errorf("模型服务「%s」没有选择模型", label)
	}

	if cr.Provider == credentials.ChatGPT {
		return nil, label, errors.New("AI 润色暂不支持 ChatGPT 登录态凭据，请选择带 API 密钥的模型服务")
	}

	key, err := a.Creds.Key(cr.ID)
	if err != nil {
		return nil, label, fmt.Errorf("读取「%s」密钥失败：%w", label, err)
	}

	protocol := "openai-completions"
	base := strings.TrimSpace(cr.BaseURL)
	if cr.Provider == credentials.Custom {
		if cr.API == "anthropic-messages" {
			protocol = "anthropic-messages"
		}
		if base == "" {
			return nil, label, fmt.Errorf("自定义服务「%s」缺少接口地址", label)
		}
	} else if p, ok := credentials.ProviderOf(cr.Provider); ok {
		if p.Listing == credentials.ListAnthropic {
			protocol = "anthropic-messages"
		}
		if base == "" {
			base = p.Base
		}
	}
	if base == "" {
		return nil, label, fmt.Errorf("模型服务「%s」缺少可用接口地址，请换用 OpenAI 兼容或 Anthropic 服务", label)
	}

	return &speech.CleanupEndpoint{
		Protocol: protocol,
		BaseURL:  base,
		Model:    model,
		APIKey:   key,
	}, label, nil
}

// TranscribeSpeech runs local whisper.cpp or OpenAI-compatible transcription,
// applies vocabulary/filler cleanup, and optionally runs AI transcript polishing.
func (a *App) TranscribeSpeech(ctx context.Context, pcm []int16, repoName string, skipCleanup bool, onStage func(speech.Phase)) (speech.TranscribeResult, error) {
	st, err := a.Settings()
	if err != nil {
		return speech.TranscribeResult{}, err
	}
	cfg := st.Voice.Normalized()

	var openAIKey string
	if cfg.Engine == speech.EngineOpenAI && a.Creds != nil {
		if k, kerr := a.Creds.SpeechKey(); kerr == nil {
			openAIKey = k
		}
	}

	var cleanupEP *speech.CleanupEndpoint
	if cfg.AICleanup.Enabled && cfg.AICleanup.Consented && !skipCleanup {
		if ep, _, rerr := a.ResolveSpeechCleanupEndpoint(cfg.AICleanup); rerr == nil {
			cleanupEP = ep
		}
	}

	a.speech.mu.Lock()
	client := a.speech.httpClient
	a.speech.mu.Unlock()

	return speech.TranscribeAndProcess(ctx, speech.TranscribeInput{
		PCM:             pcm,
		Settings:        cfg,
		SpeechRoot:      a.Layout.SpeechDir(),
		ModelsDir:       speech.ModelsDirFor(a.Layout.SpeechDir()),
		OpenAIKey:       openAIKey,
		RepoName:        repoName,
		CleanupEndpoint: cleanupEP,
		SkipCleanup:     skipCleanup,
		HTTPClient:      client,
		OnStage:         onStage,
	})
}
