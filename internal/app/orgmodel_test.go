package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOrganizationDevice(t *testing.T) {
	a := newSkillsApp(t)
	defer a.Close()
	var called atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer synthetic-device-key" || r.URL.Path != "/chat/completions" || !strings.Contains(string(b), `"reasoning_effort":"high"`) || strings.Contains(string(b), "synthetic-org") {
			t.Error("unexpected upstream request")
		}
		called.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"answer"}}]}`)
	}))
	defer up.Close()
	cr, e := a.Creds.Add("fake", "deepseek-official", up.URL, "synthetic-device-key", "deepseek-v4-flash")
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan string, 1)
	var sent atomic.Bool
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "synthetic-device-key") || strings.Contains(string(b), up.URL) || r.Header.Get("Authorization") != "Bearer synthetic-org" {
			t.Error("credential boundary")
		}
		var req struct {
			ID, Proof, Model string
			Probe            bool
			Result           json.RawMessage
		}
		json.Unmarshal(b, &req)
		switch {
		case req.Probe:
			w.WriteHeader(204)
		case req.ID == "job":
			if !strings.Contains(string(req.Result), "answer") {
				t.Error("missing response")
			}
			done <- fmt.Sprintf("%x", sha256.Sum256([]byte(req.Proof)))
			w.WriteHeader(204)
		case !sent.Swap(true):
			fmt.Fprintf(w, `{"id":"job","body":{"model":%q,"reasoning_effort":"high"}}`, req.Model)
		default:
			<-r.Context().Done()
		}
	}))
	defer gate.Close()
	ch, stop, e := a.startDevice(context.Background(), "ws", []string{"PRECINCT_GATEWAY_URL=" + gate.URL, "PRECINCT_GATEWAY_TOKEN=synthetic-org"}, OrganizationModel{Credential: cr.ID, Model: "deepseek-v4-flash", Effort: "high"})
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	select {
	case digest := <-done:
		if digest != ch || called.Load() != 1 {
			t.Fatal("incorrect route")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no reply")
	}
}
