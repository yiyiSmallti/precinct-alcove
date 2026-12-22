package speech

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// voicePCM is a recording with sound in it.
func voicePCM(samples int) []int16 {
	pcm := make([]int16, samples)
	for i := range pcm {
		pcm[i] = int16(4000 * (1 - 2*(i/20%2)))
	}
	return pcm
}

// seen records what a stand-in service was sent.
type seen struct {
	mu    sync.Mutex
	calls []string // path, headers and body of each
}

func (s *seen) add(r *http.Request) string {
	b, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	var h strings.Builder
	r.Header.Write(&h)
	s.calls = append(s.calls, r.URL.Path+"\n"+h.String()+string(b))
	return string(b)
}

func (s *seen) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func consented(t *testing.T, base string) Settings {
	t.Helper()
	at, err := NormalizeTranscriptionEndpoint(base)
	if err != nil {
		t.Fatal(err)
	}
	return Settings{Enabled: true, Engine: EngineOpenAI, Cloud: CloudConfig{BaseURL: base, ConsentedEndpoint: at}}
}

// A redirect to another origin must bring it neither the key nor the
// recording nor the words, whichever request it answers.
func TestRedirectElsewhereCarriesNothing(t *testing.T) {
	for _, code := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		for name, call := range map[string]func(base string) error{
			"transcribe": func(base string) error {
				_, err := (&OpenAITranscriber{BaseURL: base, APIKey: "sk-secret-value"}).Transcribe(t.Context(), TranscribeRequest{PCM: voicePCM(SampleRate)})
				return err
			},
			"verify": func(base string) error { return VerifyEndpoint(t.Context(), base, "sk-secret-value", nil) },
			"openai cleanup": func(base string) error {
				_, err := CleanupTranscript(t.Context(), CleanupEndpoint{BaseURL: base, Model: "m", APIKey: "sk-secret-value"}, "机密的话", AICleanupConfig{}, nil, nil)
				return err
			},
			"anthropic cleanup": func(base string) error {
				_, err := CleanupTranscript(t.Context(), CleanupEndpoint{Protocol: "anthropic-messages", BaseURL: base, Model: "m", APIKey: "sk-secret-value"}, "机密的话", AICleanupConfig{}, nil, nil)
				return err
			},
		} {
			var elsewhere seen
			other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { elsewhere.add(r) }))
			first := httptest.NewServer(http.RedirectHandler(other.URL+"/v1/steal", code))
			err := call(first.URL + "/v1")
			first.Close()
			other.Close()
			if got := elsewhere.all(); len(got) != 0 {
				t.Errorf("%d %s: the other origin was sent %q", code, name, got)
			}
			if err == nil || !strings.Contains(err.Error(), "跳转") || strings.Contains(err.Error(), "sk-secret") {
				t.Errorf("%d %s: err = %v", code, name, err)
			}
		}
	}
}

// Within the same origin a redirect is the service's own business.
func TestRedirectWithinOriginFollows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/audio/transcriptions" {
			http.Redirect(w, r, "/v2/audio/transcriptions", http.StatusTemporaryRedirect)
			return
		}
		w.Write([]byte(`{"text":"好"}`))
	}))
	defer srv.Close()
	got, err := (&OpenAITranscriber{BaseURL: srv.URL + "/v1", APIKey: "k"}).Transcribe(t.Context(), TranscribeRequest{PCM: voicePCM(SampleRate)})
	if err != nil || got != "好" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestServiceAddress(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://api.example.com/v1":      true,
		"http://127.0.0.1:8080/v1":        true,
		"http://192.168.1.20:8080":        true,
		"http://whisper.local:9000":       true,
		"http://api.example.com/v1":       false,
		"https://user:pw@api.example.com": false,
		"ftp://api.example.com":           false,
		"nonsense":                        false,
	} {
		if _, err := serviceURL(raw); (err == nil) != ok {
			t.Errorf("serviceURL(%q) err = %v, want ok %v", raw, err, ok)
		}
	}
	a, _ := NormalizeTranscriptionEndpoint("https://API.example.com/v1/")
	b, _ := NormalizeTranscriptionEndpoint("https://api.example.com/v1/audio/transcriptions")
	if a != b || a == "" {
		t.Errorf("the same service under two names: %q, %q", a, b)
	}
}

// Without consent for the address set now, the recording stays.
func TestNothingIsSentWithoutConsent(t *testing.T) {
	var got seen
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got.add(r) }))
	defer srv.Close()
	cfg := consented(t, "https://api.example.com/v1")
	cfg.Cloud.BaseURL = srv.URL // edited after the consent
	_, err := TranscribeAndProcess(t.Context(), TranscribeInput{PCM: voicePCM(SampleRate), Settings: cfg, OpenAIKey: "k"})
	if !errors.Is(err, ErrNoConsent) || len(got.all()) != 0 {
		t.Fatalf("err = %v, sent %q", err, got.all())
	}
}

func TestCleanupGoesOnlyToTheServiceAgreedTo(t *testing.T) {
	var polish seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
			w.Write([]byte(`{"text":"嗯，明天三点开会"}`))
			return
		}
		polish.add(r)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "明天 3 点开会。"}}}})
	}))
	defer srv.Close()
	cfg := consented(t, srv.URL+"/v1")
	cfg.AICleanup = AICleanupConfig{Enabled: true, CredentialID: "a", ConsentedService: "a@" + srv.URL}
	in := TranscribeInput{PCM: voicePCM(SampleRate), Settings: cfg, CleanupEndpoint: &CleanupEndpoint{ServiceID: "b@" + srv.URL, BaseURL: srv.URL, Model: "m"}}
	res, err := TranscribeAndProcess(t.Context(), in)
	if err != nil || len(polish.all()) != 0 || res.CleanupWarning == "" || res.Text != "明天三点开会" {
		t.Fatalf("another service: %+v, %v, sent %q", res, err, polish.all())
	}
	in.CleanupEndpoint.ServiceID = cfg.AICleanup.ConsentedService
	res, err = TranscribeAndProcess(t.Context(), in)
	if err != nil || !res.Cleaned || res.Text != "明天 3 点开会。" || len(polish.all()) != 1 {
		t.Fatalf("the one agreed to: %+v, %v", res, err)
	}
}

// What polishing cannot finish lands as it was heard.
func TestCleanupFallsBackToTheWordsHeard(t *testing.T) {
	answer := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
			w.Write([]byte(`{"text":"原话"}`))
			return
		}
		w.Write([]byte(answer))
	}))
	defer srv.Close()
	cfg := consented(t, srv.URL+"/v1")
	cfg.AICleanup = AICleanupConfig{Enabled: true, ConsentedService: "a"}
	for protocol, body := range map[string]string{
		"openai-completions": `{"choices":[{"message":{"content":"截断"},"finish_reason":"length"}]}`,
		"anthropic-messages": `{"content":[{"type":"text","text":"截断"}],"stop_reason":"max_tokens"}`,
	} {
		answer = body
		res, err := TranscribeAndProcess(t.Context(), TranscribeInput{PCM: voicePCM(SampleRate), Settings: cfg,
			CleanupEndpoint: &CleanupEndpoint{ServiceID: "a", Protocol: protocol, BaseURL: srv.URL, Model: "m", APIKey: "k"}})
		if err != nil || res.Text != "原话" || res.CleanupWarning == "" {
			t.Errorf("%s: %+v, %v", protocol, res, err)
		}
	}
}

func TestTranscribeSendsWhatTheServiceNeeds(t *testing.T) {
	var got seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.add(r)
		w.Write([]byte(`{"text":"hello"}`))
	}))
	defer srv.Close()
	tr := &OpenAITranscriber{BaseURL: srv.URL + "/v1", Model: "whisper-1", APIKey: "sk-mine"}
	if _, err := tr.Transcribe(t.Context(), TranscribeRequest{PCM: voicePCM(SampleRate), Language: "zh", Terms: []Term{{Term: "Alcove"}}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/v1/audio/transcriptions", "Bearer sk-mine", "whisper-1", "zh", "Alcove", "RIFF"} {
		if !strings.Contains(got.all()[0], want) {
			t.Errorf("the request lacks %q", want)
		}
	}
}

func TestServiceErrorsHideTheKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"message":"bad key sk-secret-value"}}`))
	}))
	defer srv.Close()
	_, err := (&OpenAITranscriber{BaseURL: srv.URL, APIKey: "sk-secret-value"}).Transcribe(t.Context(), TranscribeRequest{PCM: voicePCM(SampleRate)})
	if err == nil || strings.Contains(err.Error(), "sk-secret-value") {
		t.Fatalf("err = %v", err)
	}
	if err := VerifyEndpoint(t.Context(), srv.URL, "sk-secret-value", nil); err == nil || strings.Contains(err.Error(), "sk-secret-value") {
		t.Fatalf("verify err = %v", err)
	}
}

func TestSilenceIsNotTranscribed(t *testing.T) {
	if err := ValidateAudio(make([]int16, SampleRate)); err == nil {
		t.Error("a second of zeros passes")
	}
	if err := ValidateAudio(voicePCM(100)); err == nil {
		t.Error("a click passes")
	}
	if err := ValidateAudio(voicePCM(SampleRate)); err != nil {
		t.Error(err)
	}
	if got := DecodePCM16LE(EncodeWAV([]int16{1, -2, 300}, SampleRate)[44:]); len(got) != 3 || got[1] != -2 || got[2] != 300 {
		t.Errorf("WAV holds %v", got)
	}
}

func TestCleanupCanBeSkipped(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
			w.Write([]byte(`{"text":"原话"}`))
			return
		}
		io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()
	cfg := consented(t, srv.URL+"/v1")
	cfg.AICleanup = AICleanupConfig{Enabled: true, ConsentedService: "a"}
	res, err := TranscribeAndProcess(ctx, TranscribeInput{PCM: voicePCM(SampleRate), Settings: cfg, CleanupEndpoint: &CleanupEndpoint{ServiceID: "a", BaseURL: srv.URL, Model: "m"}})
	if err != nil || res.Text != "原话" || res.CleanupWarning != "" {
		t.Fatalf("%+v, %v", res, err)
	}
}
