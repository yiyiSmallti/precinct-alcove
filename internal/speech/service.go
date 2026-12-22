package speech

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

// TranscribeResult is the output of a complete dictation processing pass.
type TranscribeResult struct {
	Text           string // final text ready for insertion
	RawText        string // post-processed ASR text before AI cleanup
	Cleaned        bool   // true when AI cleanup modified or returned text
	CleanupWarning string // non-empty when AI cleanup failed and raw text was kept
}

// TranscribeInput collects all runtime parameters for one transcription pass.
type TranscribeInput struct {
	PCM             []int16
	Settings        Settings
	SpeechRoot      string
	ModelPath       string // the local model, already verified
	OpenAIKey       string
	RepoName        string
	RepoTerms       []Term
	CleanupEndpoint *CleanupEndpoint // the service AI cleanup runs on; nil when it could not be resolved
	CleanupProblem  string           // why CleanupEndpoint is nil
	HTTPClient      *http.Client
	OnStage         func(Phase) // optional phase notification (transcribing / cleaning)
}

// TranscribeAndProcess runs ASR (local whisper.cpp or OpenAI-compatible),
// deterministic filler-word/vocabulary post-processing, and optional AI cleanup
// with safe fallback to the uncleaned transcript on error or timeout.
func TranscribeAndProcess(ctx context.Context, in TranscribeInput) (TranscribeResult, error) {
	if err := ValidateAudio(in.PCM); err != nil {
		return TranscribeResult{}, err
	}
	cfg := in.Settings.Normalized()
	terms := MergeTerms(in.RepoTerms, cfg.Vocabulary, in.RepoName, cfg.UseRepoNameHint())

	// The one gate every recording passes on its way out.
	if cfg.Engine == EngineOpenAI && !cfg.CloudConsented() {
		return TranscribeResult{}, ErrNoConsent
	}

	if in.OnStage != nil {
		in.OnStage(PhaseTranscribing)
	}

	var raw string
	var err error
	req := TranscribeRequest{
		PCM:      in.PCM,
		Language: cfg.Language,
		Terms:    terms,
	}
	switch cfg.Engine {
	case EngineOpenAI:
		tr := &OpenAITranscriber{
			BaseURL: cfg.Cloud.BaseURL,
			Model:   cfg.Cloud.Model,
			APIKey:  in.OpenAIKey,
			Client:  in.HTTPClient,
		}
		raw, err = tr.Transcribe(ctx, req)
	default:
		tr := &LocalTranscriber{
			ModelPath:  in.ModelPath,
			WhisperBin: cfg.WhisperBin,
			SpeechRoot: in.SpeechRoot,
			UseGPU:     cfg.GPUEnabled(),
			Keep:       time.Duration(cfg.KeepModelMinutes) * time.Minute,
		}
		raw, err = tr.Transcribe(ctx, req)
	}
	if err != nil {
		return TranscribeResult{}, err
	}

	cleaning := cfg.AICleanup.Enabled
	protectCue := ""
	if cleaning {
		protectCue = cfg.AICleanup.EffectiveCorrectionWord()
	}
	processed := PostProcess(raw, PostProcessOptions{
		RemoveFillers: cfg.RemoveFillers(),
		Language:      cfg.Language,
		ProtectCue:    protectCue,
		Terms:         terms,
	})
	if strings.TrimSpace(processed) == "" {
		return TranscribeResult{}, ErrNoSpeech
	}

	res := TranscribeResult{Text: processed, RawText: processed}
	if !cleaning {
		return res, nil
	}
	ep := in.CleanupEndpoint
	switch {
	case ep == nil:
		res.CleanupWarning = "没有润色：" + orText(in.CleanupProblem, "没有可用的模型服务")
		return res, nil
	case cfg.AICleanup.ConsentedService == "" || ep.ServiceID != cfg.AICleanup.ConsentedService:
		// The gate dictated text passes: this service, at this address, is
		// what the user agreed to.
		res.CleanupWarning = "没有润色：润色用的模型服务变了，请在语音设置里重新确认"
		return res, nil
	}
	if in.OnStage != nil {
		in.OnStage(PhaseCleaning)
	}
	cleaned, err := CleanupTranscript(ctx, *ep, processed, cfg.AICleanup, terms, in.HTTPClient)
	switch {
	case errors.Is(err, context.Canceled):
		// Skipped by the user: the words land as heard.
	case err != nil:
		res.CleanupWarning = "没有润色，已保留原文：" + err.Error()
	default:
		res.Text, res.Cleaned = cleaned, true
	}
	return res, nil
}

var (
	// ErrNoConsent refuses to upload a recording to an address the user has
	// not agreed to.
	ErrNoConsent = errors.New("还没有同意把录音发送到这个接口，请先在语音设置里确认")
	// ErrNoSpeech is a recording with no words in it.
	ErrNoSpeech = errors.New("没有识别到说话内容")
)

func orText(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
