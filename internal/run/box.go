package run

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/myoo-ai/eval/internal/netproxy"
	"github.com/myoo-ai/eval/internal/sandbox"
	"github.com/myoo-ai/eval/internal/stub"
)

// boxConfig sets up one sandboxed environment.
type boxConfig struct {
	Kind     sandbox.Kind
	Parent   string
	Prefix   string
	Self     string
	Network  bool
	Allow    []string
	Local    bool
	Read     []string
	Mach     []string
	Path     []string
	Stubs    map[string][]stub.Rule
	DenyExec []string
}

// box is a run root with its proxy and stub server. Everything the agent
// reaches on the network or through a stub is logged here.
type box struct {
	kind   sandbox.Kind
	l      *layout
	proxy  *netproxy.Proxy
	stubs  *stub.Server
	policy sandbox.Policy
	env    *envSpec
}

// errStopped marks a run the runner ended on purpose, such as a trigger
// case after the skill loaded.
var errStopped = errors.New("stopped by the runner")

func openBox(cfg boxConfig) (*box, error) {
	l, err := newLayout(cfg.Parent, cfg.Prefix)
	if err != nil {
		return nil, err
	}
	b := &box{kind: cfg.Kind, l: l}
	b.policy = sandbox.Policy{Root: l.Root, Read: cfg.Read, DenyExec: cfg.DenyExec, LocalNetwork: cfg.Local, Mach: cfg.Mach, Self: cfg.Self}
	if cfg.Self != "" {
		b.policy.Read = append(b.policy.Read, cfg.Self)
	}
	proxyURL := ""
	if cfg.Network {
		if proxyURL, err = b.startProxy(cfg.Allow); err != nil {
			return nil, b.discard(err)
		}
	}
	if len(cfg.Stubs) > 0 {
		if err := b.startStubs(cfg); err != nil {
			return nil, b.discard(err)
		}
	}
	if err := writeGitConfig(l.Home); err != nil {
		return nil, b.discard(err)
	}
	if _, stubbed := cfg.Stubs["mktemp"]; cfg.Kind == sandbox.Seatbelt && !stubbed {
		if err := os.WriteFile(filepath.Join(l.Bin, "mktemp"), []byte(mktempShim), 0o755); err != nil {
			return nil, b.discard(fmt.Errorf("write mktemp: %w", err))
		}
	}
	b.env = baseEnv(l, cfg.Path, proxyURL)
	return b, nil
}

// mktempShim makes macOS mktemp honor TMPDIR. Without a template it uses
// the per-user temp directory, which the sandbox hides, so `mktemp -d`
// would fail for every agent. The shim adds -p "$TMPDIR" only when no
// template is given, because -p also moves relative templates.
const mktempShim = `#!/bin/sh
prev=
for a in "$@"; do
  case $prev in -t|-p) prev=; continue ;; esac
  case $a in
    -p|-p?*) exec /usr/bin/mktemp "$@" ;;
    -t|-?*t) prev=-t ;;
    -*) ;;
    *) exec /usr/bin/mktemp "$@" ;;
  esac
done
exec /usr/bin/mktemp -p "${TMPDIR:-/tmp}" "$@"
`

func (b *box) startProxy(allow []string) (string, error) {
	sock := ""
	if b.kind == sandbox.Bwrap {
		sock = filepath.Join(b.l.Root, "proxy.sock")
	}
	px, err := netproxy.Start(netproxy.Policy{Allow: allow}, sock)
	if err != nil {
		return "", fmt.Errorf("start proxy: %w", err)
	}
	b.proxy = px
	if b.kind != sandbox.Bwrap {
		b.policy.ProxyPort = px.Port()
		return px.URL(), nil
	}
	b.policy.ProxyPort, b.policy.ProxySocket = relayPort, sock
	return relayURL(px.URL())
}

func (b *box) startStubs(cfg boxConfig) error {
	names := make([]string, 0, len(cfg.Stubs))
	for name := range cfg.Stubs {
		names = append(names, name)
	}
	if err := stub.Install(b.l.Bin, names, cfg.Self); err != nil {
		return fmt.Errorf("install stubs: %w", err)
	}
	srv, err := stub.Serve(stub.SocketPath(b.l.Bin), cfg.Stubs, stub.Response{Exit: 1})
	if err != nil {
		return fmt.Errorf("start stub server: %w", err)
	}
	b.stubs = srv
	return nil
}

// execResult is how one sandboxed process ended.
type execResult struct {
	Exit     int
	TimedOut bool
	Stopped  bool
	Seconds  float64
}

// exec runs argv in the sandbox and hands each stdout line to onLine. The
// onLine callback may call stop to end the process early.
func (b *box) exec(ctx context.Context, argv []string, env map[string]string, dir string, timeout time.Duration, onLine func(line []byte, stop func()), stderr io.Writer) (execResult, error) {
	spec := *b.env
	spec.vars = map[string]string{}
	for k, v := range b.env.vars {
		spec.vars[k] = v
	}
	spec.add(env)
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if timeout > 0 {
		var cancelTimeout context.CancelFunc
		runCtx, cancelTimeout = context.WithTimeoutCause(runCtx, timeout, context.DeadlineExceeded)
		defer cancelTimeout()
	}
	cmd, err := sandbox.Command(runCtx, b.kind, b.policy, dir, spec.list(), argv)
	if err != nil {
		return execResult{}, fmt.Errorf("build sandbox command: %w", err)
	}
	cmd.Stdin = nil
	cmd.Stderr = stderr
	// A background process the agent left behind can hold stdout open
	// forever. Copying through a pipe lets WaitDelay cut it off.
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.WaitDelay = 5 * time.Second
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return execResult{}, fmt.Errorf("start %s: %w", argv[0], err)
	}
	stop := func() { cancel(errStopped) }
	done := make(chan struct{})
	go func() {
		defer close(done)
		readLines(pr, func(line []byte) {
			if onLine != nil {
				onLine(line, stop)
			}
		})
	}()
	waitErr := cmd.Wait()
	killGroup(cmd)
	pw.Close()
	<-done
	res := execResult{Seconds: time.Since(start).Seconds(), Exit: exitCode(cmd, waitErr)}
	switch cause := context.Cause(runCtx); {
	case errors.Is(cause, errStopped):
		res.Stopped = true
	case errors.Is(cause, context.DeadlineExceeded):
		res.TimedOut = true
	case ctx.Err() != nil:
		return res, ctx.Err()
	}
	return res, nil
}

func readLines(r io.Reader, fn func([]byte)) {
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			fn(trimNewline(line))
		}
		if err != nil {
			return
		}
	}
}

func trimNewline(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

// exitCode reads the exit status, which is also known when Wait gave up
// on pipes a leftover process kept open.
func exitCode(cmd *exec.Cmd, err error) int {
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	if err == nil {
		return 0
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode()
	}
	return -1
}

// close stops the proxy and the stub server. Their logs stay readable.
func (b *box) close() error {
	var errs []error
	if b.proxy != nil {
		if err := b.proxy.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close proxy: %w", err))
		}
	}
	if b.stubs != nil {
		if err := b.stubs.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close stub server: %w", err))
		}
	}
	return errors.Join(errs...)
}

// discard closes a box that failed to start. The setup error is what the
// caller reports, so close errors only join it.
func (b *box) discard(setupErr error) error {
	return errors.Join(setupErr, b.close(), b.remove())
}

// remove deletes the run root.
func (b *box) remove() error {
	if err := os.RemoveAll(b.l.Root); err != nil {
		return fmt.Errorf("remove %s: %w", b.l.Root, err)
	}
	return nil
}
