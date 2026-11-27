package app

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/myoo-ai/eval/internal/cli"
)

//go:embed templates/*.yml
var templates embed.FS

func initCommand() *cli.Command {
	return &cli.Command{
		Name:    "init",
		Summary: "create an evals directory with a suite file and 2 example cases",
		Usage:   "init [dir]",
		MaxArgs: 1,
		Run:     runInit,
	}
}

func runInit(env *cli.Env, inv *cli.Invocation) error {
	dir := filepath.Join(env.Dir, "evals")
	if len(inv.Args) > 0 {
		dir = inv.Args[0]
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(env.Dir, dir)
		}
	}
	files := map[string]string{
		"eval.yml":                     "templates/eval.yml",
		"example-task/case.yml":        "templates/task-case.yml",
		"example-trigger/case.yml":     "templates/trigger-case.yml",
		"example-task/workspace/.keep": "",
		"example-task/eval/.keep":      "",
	}
	for rel, src := range files {
		target := filepath.Join(dir, rel)
		if _, err := os.Stat(target); err == nil {
			return fmt.Errorf("%s exists already, init does not overwrite files", target)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("check %s: %w", target, err)
		}
		var data []byte
		if src != "" {
			var err error
			if data, err = templates.ReadFile(src); err != nil {
				return fmt.Errorf("read template %s: %w", src, err)
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(target), err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", target, err)
		}
	}
	fmt.Fprintf(env.Stdout, "created %s\nnext: edit the cases, then run `myoo-eval check` and `myoo-eval run`\n", dir)
	return nil
}
