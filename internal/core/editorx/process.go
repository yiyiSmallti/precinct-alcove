package editorx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/proctree"
)

// cappedBuffer keeps the first limit bytes written to it and drops the rest,
// so a tool that never stops printing cannot grow Alcove's memory.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.limit - b.buf.Len(); room < n {
		b.over = true
		p = p[:max(0, room)]
	}
	b.buf.Write(p)
	return n, nil
}

// runFilter feeds stdin to a local tool and returns what it prints. The
// tool's whole process tree goes when ctx ends.
func runFilter(ctx context.Context, dir, bin string, args []string, stdin string, maxOut int) (string, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	out, errOut := &cappedBuffer{limit: maxOut}, &cappedBuffer{limit: 16 << 10}
	cmd.Stdout, cmd.Stderr = out, errOut
	// A grandchild holding the pipes must not keep Wait from returning.
	cmd.WaitDelay = time.Second
	proctree.OwnProcessGroup(cmd)
	proctree.NoWindow(cmd)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	proctree.Contain(cmd)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
		_ = proctree.KillTree(cmd)
	case <-ctx.Done():
		_ = proctree.KillTree(cmd)
		<-done
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("超时，已停止")
		}
		return "", ctx.Err()
	}
	if out.over {
		return "", fmt.Errorf("输出超过 %d MiB", maxOut>>20)
	}
	if err != nil {
		if msg := strings.TrimSpace(errOut.buf.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return out.buf.String(), nil
}
