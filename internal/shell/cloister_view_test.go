package shell

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

func TestReadCloisterBoardURL(t *testing.T) {
	dir := t.TempDir()
	if got := readCloisterMembership(dir).boardURL(); got != "" {
		t.Fatalf("missing state.json should return empty, got %q", got)
	}
	statePath := filepath.Join(dir, "cloister", "state.json")
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		json string
		want string
	}{
		{
			name: "not joined",
			json: `{"server":"https://cloister.example.com","device_state":""}`,
			want: "",
		},
		{
			name: "pending joined",
			json: `{"server":"https://cloister.example.com/","device_state":"pending"}`,
			want: "https://cloister.example.com/board/",
		},
		{
			name: "approved joined",
			json: `{"server":"https://cloister.example.com","device_state":"approved"}`,
			want: "https://cloister.example.com/board/",
		},
		{
			name: "invalid scheme",
			json: `{"server":"javascript:alert(1)","device_state":"approved"}`,
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(statePath, []byte(tc.json), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := readCloisterMembership(dir).boardURL(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCloisterSidebarAppearsAfterJoinAndLeavesCleanly(t *testing.T) {
	dir := t.TempDir()
	a, err := app.New(app.Config{DataDir: dir, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	s := New(a)

	s.mu.Lock()
	s.refreshCloisterStateLocked()
	if s.cloisterURL != "" {
		s.mu.Unlock()
		t.Fatalf("expected empty cloisterURL before join, got %q", s.cloisterURL)
	}
	s.mu.Unlock()

	statePath := filepath.Join(dir, "cloister", "state.json")
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte(`{"server":"https://org.example.com/","device_state":"approved"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := s.Update(cloisterPluginName, "cloister", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	if s.cloisterURL != "https://org.example.com/board/" {
		s.mu.Unlock()
		t.Fatalf("expected board URL after join, got %q", s.cloisterURL)
	}
	s.page = PageCloister
	s.mu.Unlock()

	if err := os.WriteFile(statePath, []byte(`{"server":"https://org.example.com/","device_state":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(cloisterPluginName, "cloister", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cloisterURL != "" {
		t.Fatalf("expected empty cloisterURL after leave, got %q", s.cloisterURL)
	}
	if s.page != PageWaiting {
		t.Fatalf("expected page to fall back to PageWaiting after leave, got %q", s.page)
	}
}

func TestCloisterPendingDoesNotOpenWebView(t *testing.T) {
	s := &Shell{}
	s.cloisterMember = cloisterMembership{Server: "https://org.example.com", Device: "pc", State: "pending"}
	s.cloisterURL = s.cloisterMember.boardURL()
	s.openCloisterPage()
	if s.cloisterOpen || s.cloisterErr == "" {
		t.Fatal("pending device should wait for approval")
	}
}
