package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
)

// speechHost holds the voice input services, each made when first used.
type speechHost struct {
	mu         sync.Mutex
	downloader *speech.Downloader
	recorder   speech.Recorder
	httpClient *http.Client
}

// SpeechDownloader keeps the local speech models.
func (a *App) SpeechDownloader() *speech.Downloader {
	a.speech.mu.Lock()
	defer a.speech.mu.Unlock()
	if a.speech.downloader == nil {
		a.speech.downloader = speech.NewDownloader(speech.ModelsDirFor(a.Layout.SpeechDir()), a.speech.httpClient)
	}
	return a.speech.downloader
}

// SetSpeechDownloader overrides the model catalog and where it comes from
// (used by tests).
func (a *App) SetSpeechDownloader(d *speech.Downloader) {
	a.speech.mu.Lock()
	a.speech.downloader = d
	a.speech.mu.Unlock()
}

// SpeechRecorder is this computer's microphone.
func (a *App) SpeechRecorder() speech.Recorder {
	a.speech.mu.Lock()
	defer a.speech.mu.Unlock()
	if a.speech.recorder == nil {
		a.speech.recorder = speech.NewPlatformRecorder(a.Layout.SpeechDir())
	}
	return a.speech.recorder
}

// SetSpeechRecorder overrides the microphone (used by tests).
func (a *App) SetSpeechRecorder(r speech.Recorder) {
	a.speech.mu.Lock()
	a.speech.recorder = r
	a.speech.mu.Unlock()
}

// SetSpeechHTTPClient overrides the HTTP client of speech requests (used by tests).
func (a *App) SetSpeechHTTPClient(c *http.Client) {
	a.speech.mu.Lock()
	a.speech.httpClient = c
	if a.speech.downloader != nil {
		a.speech.downloader.Client = c
	}
	a.speech.mu.Unlock()
}

func (a *App) speechClient() *http.Client {
	a.speech.mu.Lock()
	defer a.speech.mu.Unlock()
	return a.speech.httpClient
}

// Voice is how voice input is set up on this computer.
func (a *App) Voice() (speech.Settings, error) {
	st, err := a.Settings()
	return st.Voice, err
}

// SaveVoice keeps v as how voice input is set up, leaving the other settings
// as they are on disk.
func (a *App) SaveVoice(v speech.Settings) error {
	st, err := a.Settings()
	if err != nil {
		return err
	}
	st.Voice = v
	return a.SaveSettings(st)
}

// SpeechEngine is the whisper.cpp command local recognition runs.
func (a *App) SpeechEngine(explicit string) (string, error) {
	return speech.FindWhisperBinary(explicit, a.Layout.SpeechDir())
}

// InstallSpeechEngine downloads whisper.cpp where its project publishes it
// (speech.EngineSpec).
func (a *App) InstallSpeechEngine(ctx context.Context, onProgress func(speech.ModelStatus)) error {
	return speech.InstallEngine(ctx, a.Layout.SpeechDir(), a.speechClient(), onProgress)
}

// SpeechReady is why a recording could not be recognized as voice input is
// set up now; nil when it can. It touches neither the network nor the
// microphone.
func (a *App) SpeechReady(cfg speech.Settings) error {
	cfg = cfg.Normalized()
	if cfg.Engine == speech.EngineOpenAI {
		if !cfg.CloudConsented() {
			return speech.ErrNoConsent
		}
		return nil
	}
	if _, err := a.SpeechEngine(cfg.WhisperBin); err != nil {
		return err
	}
	st, ok := a.SpeechDownloader().Status(cfg.Model)
	switch {
	case !ok:
		return errors.New("选中的语音模型已不可用，请在语音设置里重新选择")
	case st.Status == speech.ModelReady:
		return nil
	case st.Error != "":
		return errors.New(st.Error)
	case st.Status == speech.ModelDownloading || st.Status == speech.ModelVerifying:
		return errors.New("语音模型还在下载，完成后就能使用")
	}
	return errors.New("本机语音模型还没有下载，请在语音设置里下载")
}

// SpeechKeySet reports whether a key is kept for the transcription service
// at baseURL. It reads the system credential store.
func (a *App) SpeechKeySet(baseURL string) bool {
	at, err := speech.NormalizeTranscriptionEndpoint(baseURL)
	if err != nil {
		return false
	}
	_, err = a.Creds.SpeechKey(at)
	return err == nil
}

// SaveSpeechService checks the transcription service at baseURL, keeps its
// key, and returns it as the one the user agreed to send recordings to by
// saving it, for Settings.Voice. An empty key keeps the one saved for this
// same address; a key saved for another address is neither sent there nor
// kept.
func (a *App) SaveSpeechService(ctx context.Context, baseURL, model, key string) (speech.CloudConfig, error) {
	at, err := speech.NormalizeTranscriptionEndpoint(baseURL)
	if err != nil {
		return speech.CloudConfig{}, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		switch key, err = a.Creds.SpeechKey(at); {
		case errors.Is(err, credentials.ErrNotFound):
		case err != nil:
			return speech.CloudConfig{}, fmt.Errorf("读取已保存的密钥失败：%w", err)
		}
	}
	if err := speech.VerifyEndpoint(ctx, baseURL, key, a.speechClient()); err != nil {
		return speech.CloudConfig{}, err
	}
	if err := a.Creds.SetSpeechKey(at, key); err != nil {
		return speech.CloudConfig{}, fmt.Errorf("保存密钥失败：%w", err)
	}
	return speech.CloudConfig{BaseURL: strings.TrimSpace(baseURL), Model: strings.TrimSpace(model), ConsentedEndpoint: at}, nil
}

// ForgetSpeechKey removes the transcription service's key.
func (a *App) ForgetSpeechKey() error { return a.Creds.SetSpeechKey("", "") }

// SpeechCleanupService is a model service dictated text can be polished on.
type SpeechCleanupService struct {
	CredentialID string
	Label        string
	Host         string // where the text goes
	Model        string // the service's own
	ServiceID    string // what the user agrees to (speech.AICleanupConfig.ConsentedService)
	protocol     string
	base         string
}

// SpeechCleanupServices are the services of this computer's that AI cleanup
// can call with a key.
func (a *App) SpeechCleanupServices() ([]SpeechCleanupService, error) {
	creds, err := a.Creds.List()
	if err != nil {
		return nil, err
	}
	var out []SpeechCleanupService
	for _, c := range creds {
		if svc, ok := cleanupService(c); ok {
			out = append(out, svc)
		}
	}
	return out, nil
}

func cleanupService(c credentials.Credential) (SpeechCleanupService, bool) {
	p, ok := credentials.ProviderOf(c.Provider)
	if !ok || c.Provider == credentials.ChatGPT || c.ZCode {
		return SpeechCleanupService{}, false
	}
	svc := SpeechCleanupService{CredentialID: c.ID, Label: orText(c.Label, p.Name), Model: credentials.ModelOf(c), protocol: "openai-completions"}
	svc.base = orText(strings.TrimSpace(c.BaseURL), p.Base)
	switch {
	case c.Provider == credentials.Custom && c.API == "openai-responses":
		return SpeechCleanupService{}, false
	case c.Provider == credentials.Custom && c.API == "anthropic-messages", p.Listing == credentials.ListAnthropic:
		svc.protocol = "anthropic-messages"
	case p.Listing == credentials.ListGoogle:
		svc.base += "/openai" // Gemini's OpenAI-compatible address
	}
	u, err := url.Parse(svc.base)
	if err != nil || u.Host == "" {
		return SpeechCleanupService{}, false
	}
	svc.Host, svc.ServiceID = u.Host, c.ID+"@"+svc.base
	return svc, true
}

func orText(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// speechCleanupEndpoint is the service the user chose for AI cleanup, with
// its key. One that is gone is an error: nothing else stands in for it. The
// key is read only for the service agreed to.
func (a *App) speechCleanupEndpoint(cfg speech.AICleanupConfig) (*speech.CleanupEndpoint, error) {
	if cfg.CredentialID == "" {
		return nil, errors.New("还没有选择润色用的模型服务")
	}
	services, err := a.SpeechCleanupServices()
	if err != nil {
		return nil, err
	}
	for _, svc := range services {
		if svc.CredentialID != cfg.CredentialID {
			continue
		}
		if svc.ServiceID != cfg.ConsentedService {
			return nil, errors.New("润色用的模型服务变了，请在语音设置里重新确认")
		}
		key, err := a.Creds.Key(svc.CredentialID)
		if err != nil {
			return nil, fmt.Errorf("读取「%s」的密钥失败", svc.Label)
		}
		return &speech.CleanupEndpoint{
			ServiceID: svc.ServiceID,
			Protocol:  svc.protocol,
			BaseURL:   svc.base,
			Model:     orText(strings.TrimSpace(cfg.Model), svc.Model),
			APIKey:    key,
		}, nil
	}
	return nil, errors.New("润色用的模型服务已被删除，请在语音设置里重新选择")
}

// TranscribeSpeech turns a recording into text as voice input is set up now:
// recognized here or by the service agreed to, corrected, and polished when
// that is on. repoName is the workspace dictated in.
func (a *App) TranscribeSpeech(ctx context.Context, pcm []int16, repoName string, onStage func(speech.Phase)) (speech.TranscribeResult, error) {
	var res speech.TranscribeResult
	voice, err := a.Voice()
	if err != nil {
		return res, err
	}
	cfg := voice.Normalized()
	in := speech.TranscribeInput{
		PCM:        pcm,
		Settings:   cfg,
		SpeechRoot: a.Layout.SpeechDir(),
		RepoName:   repoName,
		HTTPClient: a.speechClient(),
		OnStage:    onStage,
	}
	if err := a.SpeechReady(cfg); err != nil {
		return res, err
	}
	if cfg.Engine == speech.EngineOpenAI {
		in.OpenAIKey, err = a.Creds.SpeechKey(cfg.Cloud.ConsentedEndpoint)
		if err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return res, fmt.Errorf("读取语音接口的密钥失败：%w", err)
		}
	} else if in.ModelPath, err = a.SpeechDownloader().Verify(ctx, cfg.Model); err != nil {
		return res, err
	}
	if cfg.AICleanup.Enabled {
		if in.CleanupEndpoint, err = a.speechCleanupEndpoint(cfg.AICleanup); err != nil {
			in.CleanupProblem = err.Error()
		}
	}
	return speech.TranscribeAndProcess(ctx, in)
}
