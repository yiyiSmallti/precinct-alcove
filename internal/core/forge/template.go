package forge

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
)

// templateMax is the largest template read; a longer file is not one.
const templateMax = 64 << 10

// Template is the repository's template for a pull request's description, as
// dir has it checked out, "" without one. It never leaves the repository,
// whatever a link in it points at.
func Template(ctx context.Context, dir string) (string, error) {
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(top)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, at := range []struct{ dir, name string }{
		{".github", "pull_request_template.md"}, {".", "pull_request_template.md"}, {"docs", "pull_request_template.md"},
		{".gitea", "pull_request_template.md"}, {".forgejo", "pull_request_template.md"},
		{".gitlab/merge_request_templates", "default.md"},
	} {
		list, err := fs.ReadDir(root.FS(), at.dir)
		if err != nil {
			continue
		}
		for _, e := range list {
			if !strings.EqualFold(e.Name(), at.name) || !e.Type().IsRegular() {
				continue
			}
			f, err := root.Open(at.dir + "/" + e.Name())
			if err != nil {
				return "", err
			}
			b, err := io.ReadAll(io.LimitReader(f, templateMax+1))
			f.Close()
			if err != nil {
				return "", err
			}
			if len(b) > templateMax {
				return "", errors.New("说明模板过大")
			}
			return strings.TrimSpace(string(b)), nil
		}
	}
	return "", nil
}
