package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func execGitCLI(bin string, args, env []string) error {
	switch strings.ToLower(filepath.Ext(bin)) {
	case ".cmd", ".bat":
		data, err := os.ReadFile(bin)
		if err != nil {
			return err
		}
		script, err := gitNodeEntry(bin, data)
		if err != nil {
			return err
		}
		bin = os.Getenv("ALCOVE_NODE")
		if bin == "" {
			bin = "node"
		}
		args = append([]string{script}, args...)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = env, os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
