package speech

import (
	"context"
	"errors"
	"net/http"
	"strings"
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
	ModelsDir       string
	OpenAIKey       string
	RepoName        string
	RepoTerms       []Term
	CleanupEndpoint *CleanupEndpoint // non-nil when AI cleanup is enabled & resolved
	SkipCleanup     bool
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
		spec, ok := ModelByID(cfg.Model)
		if !ok {
			spec, _ = ModelByID(DefaultLocalModelID)
		}
		tr := &LocalTranscriber{
			ModelPath:  ModelPath(in.ModelsDir, spec),
			WhisperBin: cfg.WhisperBin,
			SpeechRoot: in.SpeechRoot,
			UseGPU:     cfg.GPUEnabled(),
		}
		raw, err = tr.Transcribe(ctx, req)
	}
	if err != nil {
		return TranscribeResult{}, err
	}

	protectCue := ""
	if cfg.AICleanup.Enabled && cfg.AICleanup.Consented && !in.SkipCleanup {
		protectCue = cfg.AICleanup.EffectiveCorrectionWord()
	}
	processed := PostProcess(raw, PostProcessOptions{
		RemoveFillers: cfg.RemoveFillers(),
		Language:      cfg.Language,
		ProtectCue:    protectCue,
		Terms:         terms,
	})
	if strings.TrimSpace(processed) == "" {
		return TranscribeResult{}, errors.New("没有识别到语音内容")
	}

	res := TranscribeResult{
		Text:    processed,
		RawText: processed,
	}

	if cfg.AICleanup.Enabled && cfg.AICleanup.Consented && !in.SkipCleanup {
		if in.CleanupEndpoint == nil {
			res.CleanupWarning = "AI 润色未配置可用模型服务，已保留原始识别文本"
			return res, nil
		}
		if in.OnStage != nil {
			in.OnStage(PhaseCleaning)
		}
		cleaned, cerr := CleanupTranscript(ctx, *in.CleanupEndpoint, processed, cfg.AICleanup, terms, in.HTTPClient)
		if cerr != nil {
			if errors.Is(cerr, context.Canceled) {
				res.CleanupWarning = "已跳过 AI 润色，保留原始识别文本"
			} else {
				res.CleanupWarning = "AI 润色失败，已保留原始识别文本：" + cerr.Error()
			}
			return res, nil
		}
		res.Text = cleaned
		res.Cleaned = true
	}
	return res, nil
}
