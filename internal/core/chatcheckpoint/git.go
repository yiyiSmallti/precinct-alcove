package chatcheckpoint

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Paths already ignored before a prompt must not become deletion candidates
// when that prompt changes .gitignore. Only their names are recorded.
type gitMetadata struct {
	OID     string
	Ignored map[string]bool
	Modes   map[string]fs.FileMode
}

func (m gitMetadata) ignored(name string) bool {
	for name != "." {
		if m.Ignored[name] {
			return true
		}
		name = filepath.ToSlash(filepath.Dir(name))
	}
	return false
}

const refPrefix = "refs/alcove/checkpoints/"

func validOID(s string) bool {
	_, err := hex.DecodeString(s)
	return (len(s) == 40 || len(s) == 64) && err == nil
}

func (s Store) git(ctx context.Context, in io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "-c", "core.longpaths=true", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir = s.Dir
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "GIT_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = in
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s 失败：%w", args[0], err)
	}
	return out, nil
}

// fast-import consumes raw blobs, so clean/smudge filters, line endings,
// HEAD and the user's index play no part in the checkpoint tree.
func (s Store) saveGit(ctx context.Context, id string, files tree) (string, error) {
	ref := refPrefix + key(id)
	var in bytes.Buffer
	fmt.Fprintf(&in, "commit %s\ncommitter Alcove <checkpoint@localhost> 0 +0000\ndata 10\ncheckpoint\ndeleteall\n", ref)
	for name, f := range files {
		mode := "100644"
		if f.mode&0100 != 0 {
			mode = "100755"
		}
		// Quote even a leading double quote. safe has excluded CR, LF and backslash.
		fmt.Fprintf(&in, "M %s inline \"%s\"\ndata %d\n", mode, strings.ReplaceAll(name, "\"", "\\\""), len(f.data))
		in.Write(f.data)
		in.WriteByte('\n')
	}
	in.WriteString("\ndone\n")
	if _, err := s.git(ctx, &in, "fast-import", "--quiet", "--done"); err != nil {
		return "", err
	}
	out, err := s.git(ctx, nil, "rev-parse", "--verify", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (s Store) checkIndex(ctx context.Context) error {
	lock, err := s.git(ctx, nil, "rev-parse", "--git-path", "index.lock")
	if err != nil {
		return err
	}
	path := strings.TrimSpace(string(lock))
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.Dir, path)
	}
	if _, err = os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("Git 暂存区正忙，请稍后再试")
	}
	return nil
}

func (s Store) loadGit(ctx context.Context, id string, meta gitMetadata) (tree, error) {
	if err := s.checkIndex(ctx); err != nil {
		return nil, err
	}
	oid := meta.OID
	out, err := s.git(ctx, nil, "rev-parse", "--verify", refPrefix+key(id))
	if err != nil || !validOID(oid) || strings.TrimSpace(string(out)) != oid {
		return nil, errors.New("Git 快照已失效")
	}
	list, err := s.git(ctx, nil, "ls-tree", "-rzl", "--full-tree", oid)
	if err != nil {
		return nil, err
	}
	var names []string
	var sizes []int
	var batch strings.Builder
	files := tree{}
	left := maxBytes
	for _, line := range strings.Split(string(list), "\x00") {
		if line == "" {
			continue
		}
		info, name, _ := strings.Cut(line, "\t")
		var mode, typ, hash string
		var size int
		if _, err := fmt.Sscan(info, &mode, &typ, &hash, &size); err != nil || size < 0 || !validOID(hash) || typ != "blob" || !safe(name) || (mode != "100644" && mode != "100755") {
			return nil, errors.New("Git 快照格式无效")
		}
		if size > left || len(names) >= maxFiles {
			return nil, tooLarge
		}
		left -= size
		names = append(names, name)
		sizes = append(sizes, size)
		batch.WriteString(hash + "\n")
		perm, ok := meta.Modes[name]
		if !ok {
			return nil, errors.New("缺少快照文件权限")
		}
		files[name] = file{mode: perm}
	}
	blobs, err := s.git(ctx, strings.NewReader(batch.String()), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	for i, name := range names {
		n := bytes.IndexByte(blobs, '\n')
		if n < 0 || len(blobs) < n+2+sizes[i] || !bytes.Contains(blobs[:n], []byte(" blob ")) {
			return nil, errors.New("Git 快照内容不完整")
		}
		files[name] = file{files[name].mode, blobs[n+1 : n+1+sizes[i]]}
		blobs = blobs[n+2+sizes[i]:]
	}
	return files, nil
}
