package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/development"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/pkg"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	env := pkg.Env{GOOS: runtime.GOOS, AlcoveVersion: os.Getenv("ALCOVE_PLUGIN_HOST_VERSION")}
	if env.AlcoveVersion == "" {
		env.AlcoveVersion = "0.1.0"
	}
	var p *pkg.Package
	var err error
	switch {
	case len(args) == 3 && args[0] == "create":
		return development.Create(args[1], args[2])
	case len(args) == 3 && args[0] == "pack":
		p, err = development.Pack(args[1], args[2], env)
	case len(args) == 2 && args[0] == "validate":
		st, e := os.Stat(args[1])
		if e != nil {
			return e
		}
		if st.IsDir() {
			tmp, e := os.MkdirTemp("", "alcove-validate-")
			if e != nil {
				return e
			}
			defer os.RemoveAll(tmp)
			p, err = development.Pack(args[1], filepath.Join(tmp, "plugin.tgz"), env)
		} else {
			p, err = development.Validate(args[1], env)
		}
	default:
		return errors.New("用法：alcove-plugin create <新目录> <包名> | validate <目录或 tgz> | pack <目录> <新 tgz 路径>")
	}
	if err == nil {
		fmt.Printf("%s@%s 校验通过（安装时另验签）\n", p.Name, p.Version)
	}
	return err
}
