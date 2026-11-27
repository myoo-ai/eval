// Command myoo-eval evaluates agent skills, plugins and rules by running
// coding agents in a sandbox with and without them.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/myoo-ai/eval/internal/app"
	"github.com/myoo-ai/eval/internal/cli"
	"github.com/myoo-ai/eval/internal/sandbox"
	"github.com/myoo-ai/eval/internal/stub"
)

// version gets set at build time with -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	self, err := os.Executable()
	if err == nil {
		if resolved, rerr := filepath.EvalSymlinks(self); rerr == nil {
			self = resolved
		}
	}
	if socket, name, ok := stub.Detect(self); ok {
		os.Exit(stub.RunClient(socket, name, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == sandbox.RelayCommand {
		os.Exit(sandbox.RunRelay(os.Args[2:]))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "err: locate the myoo-eval binary: %v\n", err)
		os.Exit(1)
	}
	dir, err := os.Getwd()
	if err != nil {
		dir = "."
	}
	os.Exit(app.Run(os.Args[1:], &cli.Env{
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Dir:     dir,
		Version: version,
		Self:    self,
	}))
}
