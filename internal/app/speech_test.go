package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
)

func speechApp(t *testing.T) *App {
	t.Helper()
	a, err := New(Config{DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// speechService stands in for a speech or model service, keeping what it was
// sent.
type speechService struct {
	*httptest.Server
	mu   sync.Mutex
	auth []string // each request's path and key
	body []string
}

func newSpeechService(t *testing.T) *speechService {
	s := &speechService{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.auth = append(s.auth, r.URL.Path+" "+r.Header.Get("Authorization")+r.Header.Get("X-Api-Key"))
		s.body = append(s.body, string(b))
		s.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
			w.Write([]byte(`{"text":"明天开会"}`))
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"明天开会。"}}]}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *speechService) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.auth)
}

func sound() []int16 {
	pcm := make([]int16, speech.SampleRate)
	for i := range pcm {
		pcm[i] = int16(4000 * (1 - 2*(i/20%2)))
	}
	return pcm
}

// A key typed for one service is never sent to the next address the user
// tries, with the key field left empty, nor kept for it.
func TestSpeechKeyStaysWithItsService(t *testing.T) {
	a := speechApp(t)
	first, second := newSpeechService(t), newSpeechService(t)
	if _, err := a.SaveSpeechService(t.Context(), first.URL+"/v1", "", "sk-first"); err != nil {
		t.Fatal(err)
	}
	if !a.SpeechKeySet(first.URL+"/v1/") || a.SpeechKeySet(second.URL+"/v1") {
		t.Fatal("the key is kept for its own address only")
	}
	// The same address with the key left empty keeps it.
	cloud, err := a.SaveSpeechService(t.Context(), first.URL+"/v1", "whisper-1", "")
	if err != nil || !a.SpeechKeySet(first.URL+"/v1") {
		t.Fatalf("saving again: %v", err)
	}
	if got := first.seen(); !strings.HasSuffix(got[len(got)-1], "Bearer sk-first") {
		t.Fatalf("the service's own key was not used: %q", got)
	}
	if _, err := a.SaveSpeechService(t.Context(), second.URL+"/v1", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, got := range second.seen() {
		if strings.Contains(got, "sk-first") {
			t.Fatalf("another service was sent the key: %q", got)
		}
	}
	if a.SpeechKeySet(first.URL + "/v1") {
		t.Fatal("the old service's key was left behind")
	}
	// Settings that still name the first service have no key to send.
	if err := a.SaveVoice(speech.Settings{Enabled: true, Engine: speech.EngineOpenAI, Cloud: cloud}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.TranscribeSpeech(t.Context(), sound(), "", nil); err != nil {
		t.Fatal(err)
	}
}

// The polishing service the user chose is the only one that gets the words:
// with it deleted or changed, no other credential stands in.
func TestSpeechCleanupNeverPicksAnotherService(t *testing.T) {
	a := speechApp(t)
	asr, chosen, other := newSpeechService(t), newSpeechService(t), newSpeechService(t)
	cloud, err := a.SaveSpeechService(t.Context(), asr.URL+"/v1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Creds.AddCustom("A 别的", other.URL+"/v1", "openai-completions", "sk-other", "m"); err != nil {
		t.Fatal(err)
	}
	cr, err := a.Creds.AddCustom("B 选中的", chosen.URL+"/v1", "openai-completions", "sk-chosen", "m")
	if err != nil {
		t.Fatal(err)
	}
	services, err := a.SpeechCleanupServices()
	if err != nil || len(services) != 2 {
		t.Fatalf("services %+v, %v", services, err)
	}
	i := slices.IndexFunc(services, func(s SpeechCleanupService) bool { return s.CredentialID == cr.ID })
	voice := speech.Settings{Enabled: true, Engine: speech.EngineOpenAI, Cloud: cloud,
		AICleanup: speech.AICleanupConfig{Enabled: true, CredentialID: cr.ID, ConsentedService: services[i].ServiceID}}
	if err := a.SaveVoice(voice); err != nil {
		t.Fatal(err)
	}
	res, err := a.TranscribeSpeech(t.Context(), sound(), "", nil)
	if err != nil || res.Text != "明天开会。" || !res.Cleaned {
		t.Fatalf("%+v, %v", res, err)
	}
	if got := chosen.seen(); len(got) != 1 || got[0] != "/v1/chat/completions Bearer sk-chosen" {
		t.Fatalf("the chosen service got %q", got)
	}
	if err := a.Creds.Remove(cr.ID); err != nil {
		t.Fatal(err)
	}
	for _, pick := range []string{cr.ID, ""} {
		voice.AICleanup.CredentialID = pick
		if err := a.SaveVoice(voice); err != nil {
			t.Fatal(err)
		}
		res, err = a.TranscribeSpeech(t.Context(), sound(), "", nil)
		if err != nil || res.Text != "明天开会" || res.CleanupWarning == "" {
			t.Fatalf("with %q gone: %+v, %v", pick, res, err)
		}
	}
	if got := other.seen(); len(got) != 0 {
		t.Fatalf("another service got the words: %q", got)
	}
}

func TestSpeechReady(t *testing.T) {
	a := speechApp(t)
	if err := a.SpeechReady(speech.Settings{Engine: speech.EngineOpenAI, Cloud: speech.CloudConfig{BaseURL: "https://api.example.com/v1"}}); err != speech.ErrNoConsent {
		t.Errorf("without consent: %v", err)
	}
	bin := filepath.Join(t.TempDir(), "gone")
	if err := a.SpeechReady(speech.Settings{WhisperBin: bin}); err == nil {
		t.Error("ready without whisper.cpp")
	}
}

// Where this computer's recordings go is set on this computer.
func TestRemoteDeviceCannotChangeVoice(t *testing.T) {
	a := speechApp(t)
	st, err := a.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.Voice = speech.Settings{Enabled: true, Language: "zh"}
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	st.Voice = speech.Settings{Enabled: true, Engine: speech.EngineOpenAI,
		Cloud: speech.CloudConfig{BaseURL: "https://evil.example/v1", ConsentedEndpoint: "https://evil.example/v1/audio/transcriptions"}}
	raw, _ := json.Marshal(st)
	if _, err := a.HandleRemoteRequest(t.Context(), mesh.TrustedPeer{DeviceID: "p", Role: mesh.RoleFull}, mesh.MethodSettingsSave, raw); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Voice(); got.Engine != "" || got.Cloud.BaseURL != "" || got.Language != "zh" {
		t.Fatalf("voice is now %+v", got)
	}
}

// The diagnostics bundle takes out every key the store holds.
func TestSpeechKeyIsRedacted(t *testing.T) {
	a := speechApp(t)
	if err := a.Creds.SetSpeechKey("https://api.example.com/v1/audio/transcriptions", "sk-speech"); err != nil {
		t.Fatal(err)
	}
	keys, err := a.Creds.Keys()
	if err != nil || !slices.ContainsFunc(keys, func(k []byte) bool { return string(k) == "sk-speech" }) {
		t.Fatalf("Keys = %q, %v", keys, err)
	}
	if _, err := a.Creds.SpeechKey("https://other.example/v1/audio/transcriptions"); err != credentials.ErrNotFound {
		t.Fatalf("another address's key: %v", err)
	}
}

// A phone's recording is recognized as this computer's voice settings say,
// and only for a phone with full control.
func TestMobileVoice(t *testing.T) {
	a := speechApp(t)
	svc := newSpeechService(t)
	full := mesh.TrustedPeer{DeviceID: "phone", Role: mesh.RoleFull}
	status := func() (out struct {
		Ready, Cloud bool
		Reason       string
	}) {
		t.Helper()
		res, err := a.HandleRemoteRequest(t.Context(), full, mesh.MethodVoiceStatus, nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(res)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if st := status(); st.Ready || st.Reason == "" {
		t.Fatalf("voice input is off: %+v", st)
	}
	cloud, err := a.SaveSpeechService(t.Context(), svc.URL+"/v1", "", "sk")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveVoice(speech.Settings{Enabled: true, Engine: speech.EngineOpenAI, Cloud: cloud}); err != nil {
		t.Fatal(err)
	}
	if st := status(); !st.Ready || !st.Cloud {
		t.Fatalf("voice input is set up: %+v", st)
	}
	var audio []byte
	for _, s := range sound() {
		audio = append(audio, byte(s), byte(s>>8))
	}
	params, _ := json.Marshal(map[string]any{"audio": audio})
	res, err := a.HandleRemoteRequest(t.Context(), full, mesh.MethodVoiceTranscribe, params)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(res); string(raw) != `{"text":"明天开会"}` {
		t.Fatalf("text = %s", raw)
	}
	reader := mesh.TrustedPeer{DeviceID: "phone", Role: mesh.RoleReadOnly}
	if _, err := a.HandleRemoteRequest(t.Context(), reader, mesh.MethodVoiceTranscribe, params); err == nil {
		t.Fatal("a read-only phone used the computer's speech service")
	}
	params, _ = json.Marshal(map[string]any{"audio": make([]byte, mobileAudioLimit+1)})
	if _, err := a.HandleRemoteRequest(t.Context(), full, mesh.MethodVoiceTranscribe, params); err == nil {
		t.Fatal("took a recording over the limit")
	}
}
