package gitops

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"strings"
	"time"
)

// The tracking reflog may still know where this branch started, even if
// upstream has since dropped commits. Capture that boundary before fetching.
// A private ref pins the fetched tip against simultaneous background fetches.
func (s *Snapshot) rebaseOnto(ctx context.Context, remote, source, tracking string) error {
	fork, err := s.git(ctx, "merge-base", "--fork-point", tracking, "HEAD")
	if err != nil {
		fork = "" // No useful reflog; use Git's usual merge base.
	}
	ref := "refs/alcove/rebase/" + rand.Text()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = s.do(cleanup, "update-ref", "-d", ref)
	}()
	if err := s.do(ctx, "fetch", "--no-write-fetch-head", "--", remote, "+"+source+":"+ref, "+"+source+":"+tracking); err != nil {
		return err
	}
	args := []string{"rebase", "--autostash"}
	if fork = strings.TrimSpace(fork); fork != "" {
		args = append(args, "--onto", ref, fork)
	} else {
		args = append(args, ref)
	}
	if err := s.do(ctx, args...); err != nil {
		return err
	}
	return s.checkConflicts(ctx)
}

func pullUsesRebase(config map[string]string, prefix string) bool {
	v, ok := config[prefix+"rebase"]
	if !ok {
		v = config["pull.rebase"]
	}
	switch strings.ToLower(v) {
	case "false", "off", "no", "":
		return false
	}
	return strings.Trim(v, "0") != ""
}

// Pull honors the configured strategy except when Git's whitespace-blind
// patch comparison could silently drop a distinct local edit.
func (s *Snapshot) pull(ctx context.Context, sync bool) error {
	tracking := s.tips["refs/remotes/"+s.Upstream]
	probe := s.pullRebase && (s.Ahead > 0 || tracking == "" || sync)
	merge := false
	if probe && !sync && s.Ahead > 0 && s.Behind > 0 {
		merge = s.patchCollision(ctx, tracking)
	}
	if sync || probe && !merge {
		if err := s.do(ctx, "fetch", "--", s.remote); err != nil {
			return err
		}
		if probe {
			tip, err := s.git(ctx, "rev-parse", "--verify", "@{upstream}^{commit}")
			if err != nil {
				return err
			}
			merge = s.patchCollision(ctx, strings.TrimSpace(tip))
		}
	}
	args := []string{"pull", "--no-edit"}
	if merge {
		args = append(args, "--no-rebase")
	}
	err := s.do(ctx, args...)
	if !merge && err != nil && strings.Contains(err.Error(), "Need to specify how to reconcile divergent branches") {
		err = s.do(ctx, append(args, "--no-rebase")...)
	}
	return err
}

// Check only commits that Git marked equivalent. If the comparison cannot
// prove safety (including output overflow), prefer merge to dropping a patch.
func (s *Snapshot) patchCollision(ctx context.Context, upstream string) bool {
	if upstream == "" {
		return true
	}
	if upstream == s.Head {
		return false
	}
	marked, err := s.git(ctx, "rev-list", "--left-right", "--cherry-mark", s.Head+"..."+upstream)
	if err != nil {
		return true
	}
	var ids []string
	for row := range strings.SplitSeq(marked, "\n") {
		if id, ok := strings.CutPrefix(row, "="); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return false
	}
	right, err := s.git(ctx, "rev-list", s.Head+".."+upstream)
	if err != nil {
		return true
	}
	remote := map[string]bool{}
	for id := range strings.SplitSeq(right, "\n") {
		remote[id] = true
	}
	// A NUL-delimited header cannot be confused with diff content.
	raw, err := s.run(ctx, strings.Join(ids, "\n")+"\n", "log", "--no-walk=unsorted",
		"--root", "--no-merges", "--no-renames", "--no-color", "--no-ext-diff",
		"--no-textconv", "--no-show-signature", "--full-index", "--unified=3",
		"--inter-hunk-context=0", "--diff-algorithm=myers", "--no-indent-heuristic",
		"--format=%x00%H%x00", "-p", "--stdin")
	if err != nil {
		return true
	}
	parts := strings.Split(raw, "\x00")
	if len(parts) != 1+2*len(ids) {
		return true
	}
	twins := map[[32]byte]bool{}
	var local [][32]byte
	for i, id := range ids {
		if parts[2*i+1] != id {
			return true
		}
		hash := exactPatch(parts[2*i+2])
		if remote[id] {
			twins[hash] = true
		} else {
			local = append(local, hash)
		}
	}
	for _, hash := range local {
		if !twins[hash] {
			return true
		}
	}
	return len(local) == 0
}

// Ignore offsets and whitespace in context, but preserve every byte of
// additions/deletions. Binary patches need the full blob IDs as proof.
func exactPatch(patch string) [32]byte {
	var out strings.Builder
	var index string
	contextLine := false
	for line := range strings.SplitSeq(patch, "\n") {
		switch {
		case line == "", strings.HasPrefix(line, "@@ "):
			continue
		case strings.HasPrefix(line, "index "):
			index = line
			continue
		case strings.HasPrefix(line, "Binary files "):
			out.WriteString(index + "\n")
		case strings.HasPrefix(line, "\\ ") && contextLine:
			continue
		}
		contextLine = strings.HasPrefix(line, " ")
		if contextLine {
			out.WriteByte(' ')
			for i := 1; i < len(line); i++ {
				if b := line[i]; b != ' ' && b != '\t' && b != '\r' {
					out.WriteByte(b)
				}
			}
		} else {
			out.WriteString(line)
		}
		out.WriteByte('\n')
	}
	return sha256.Sum256([]byte(out.String()))
}
