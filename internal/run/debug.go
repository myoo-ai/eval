package run

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/myoo-ai/eval/internal/netproxy"
	"github.com/myoo-ai/eval/internal/sandbox"
)

// ShellOptions configure Shell.
type ShellOptions struct {
	Sandbox sandbox.Kind
	Self    string
	Allow   []string
	Read    []string
	Dir     string
	Stdout  io.Writer
	Stderr  io.Writer
}

// Shell runs one command in a fresh sandbox, with the same environment an
// agent gets, and returns its exit code and the proxy log. It is for
// checking what an agent can and cannot reach.
func Shell(ctx context.Context, o ShellOptions, argv []string) (int, []netproxy.Entry, error) {
	parent, err := workDir("myoo-eval-shell-")
	if err != nil {
		return 0, nil, err
	}
	defer os.RemoveAll(parent)
	b, err := openBox(boxConfig{Kind: o.Sandbox, Parent: parent, Prefix: "shell-", Self: o.Self, Network: true, Allow: o.Allow, Read: o.Read})
	if err != nil {
		return 0, nil, err
	}
	dir := b.l.Work
	if o.Dir != "" {
		if err := copyWorkspace(o.Dir, b.l.Work); err != nil {
			return 0, nil, b.discard(err)
		}
	}
	echo := func(line []byte, _ func()) {
		fmt.Fprintf(o.Stdout, "%s\n", line)
	}
	res, err := b.exec(ctx, argv, nil, dir, 0, echo, o.Stderr)
	entries := b.proxy.Entries()
	if cerr := b.discard(nil); cerr != nil && err == nil {
		err = cerr
	}
	return res.Exit, entries, err
}

// SelfCheck runs the sandbox escape probes and returns them.
func SelfCheck(ctx context.Context, kind sandbox.Kind, self string) ([]sandbox.Probe, error) {
	parent, err := workDir("myoo-eval-check-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(parent)
	b, err := openBox(boxConfig{Kind: kind, Parent: parent, Prefix: "check-", Self: self})
	if err != nil {
		return nil, err
	}
	probes, err := sandbox.SelfTest(ctx, kind, b.policy, b.env.list())
	if cerr := b.discard(nil); cerr != nil && err == nil {
		err = cerr
	}
	return probes, err
}
