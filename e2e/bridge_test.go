//go:build e2e

package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// scriptedAnswerer answers approvals with a fixed outcome and questions with
// the last option of each question, recording what it was asked.
type scriptedAnswerer struct {
	mu        sync.Mutex
	outcome   string
	approvals []alrt.ApprovalRequest
	questions []alrt.QuestionRequest
}

func (a *scriptedAnswerer) Approve(ctx context.Context, runtimeID string, req alrt.ApprovalRequest) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.approvals = append(a.approvals, req)
	return a.outcome, nil
}

func (a *scriptedAnswerer) AnswerQuestions(ctx context.Context, runtimeID string, req alrt.QuestionRequest) ([]alrt.Answer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.questions = append(a.questions, req)
	var out []alrt.Answer
	for _, q := range req.Questions {
		ans := alrt.Answer{ID: q.ID, Selected: []string{}}
		if n := len(q.Options); n > 0 {
			ans.Selected = []string{q.Options[n-1].Label}
		}
		out = append(out, ans)
	}
	return out, nil
}

func turn(ctx context.Context, p *alrt.Process, session string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if _, err := p.PromptText(ctx, session, "do it"); err != nil {
		return err
	}
	return p.Wait(ctx, session)
}

func approvalDetail(a *scriptedAnswerer) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.approvals) == 0 {
		return "没有收到审批请求"
	}
	return "原因：" + a.approvals[0].DisplayReason.Text("zh")
}

func toolResultContains(events []alrt.Event, s string) bool {
	for _, e := range events {
		if strings.Contains(string(e.Params), `"tool/result"`) && strings.Contains(string(e.Params), s) {
			return true
		}
	}
	return false
}

func waitFor(cond func() bool, d time.Duration) error {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("condition not met in time")
}

// packDir tars dir as an npm package (entries under package/).
func packDir(dir, out string) (string, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		tw.WriteHeader(&tar.Header{Name: "package/" + filepath.ToSlash(rel), Mode: 0o644, Size: int64(len(data)), ModTime: time.Unix(499162500, 0), Typeflag: tar.TypeReg})
		_, err = tw.Write(data)
		return err
	})
	if err != nil {
		return "", err
	}
	tw.Close()
	gz.Close()
	path := filepath.Join(out, "alcove-bridge.tgz")
	return path, os.WriteFile(path, buf.Bytes(), 0o644)
}
