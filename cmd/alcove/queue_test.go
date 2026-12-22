package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestQueueCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduler", "tasks.log")
	var out bytes.Buffer
	if err := printQueue(t.Context(), &out, path, false, false, 0); err != nil || !strings.Contains(out.String(), "没有") {
		t.Fatal(out.String(), err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a look created the journal")
	}
	s, err := sched.Open(path, sched.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Configure("limit", sched.Limits{Global: 1})
	for _, id := range []string{"a", "b"} {
		s.Submit("new/"+id, sched.Spec{ID: id, Kind: "k", Payload: "secret prompt"})
	}
	a, err := s.Claim("claim", "a", "w")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var follow lockedBuffer
	done := make(chan error, 1)
	go func() { done <- printQueue(ctx, &follow, path, true, true, time.Millisecond) }()
	wait := func(want string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !strings.Contains(follow.String(), want); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(want, follow.String())
			}
		}
	}
	wait(`"position":1,"reason":"已达到全局并发上限"`)
	s.Finish("end", "a", a.Active().Lease, sched.Success, "")
	wait(`"event":"finish"`)
	wait(`"state":"succeeded"`)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := printQueue(t.Context(), &out, path, false, false, 0); err != nil || !strings.Contains(out.String(), "排队第 1 位\tb") {
		t.Fatal(out.String(), err)
	}
	if strings.Contains(out.String()+follow.String(), "secret") {
		t.Fatal("leaked the prompt")
	}
}
