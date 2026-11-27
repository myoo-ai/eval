package app

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"strconv"

	"github.com/myoo-ai/eval/internal/cli"
	"github.com/myoo-ai/eval/internal/harness"
	"github.com/myoo-ai/eval/internal/run"
	"github.com/myoo-ai/eval/internal/sandbox"
)

func sandboxCommand() *cli.Command {
	return &cli.Command{
		Name:    "sandbox",
		Summary: "run a command in the agent sandbox and print what it reached",
		Usage:   "sandbox [flags] -- <command> [args...]",
		Help: `The command gets the same isolation an agent gets: a fresh home, no access
to your home directory, and network only through the logging proxy. Use it
to check that a toolchain works inside the sandbox, or that a host stays
unreachable.`,
		MinArgs: 1,
		MaxArgs: -1,
		Flags: []cli.Flag{
			{Long: "allow", Kind: cli.String, Value: "hosts", Usage: "hosts the proxy lets through, comma separated"},
			{Long: "read", Kind: cli.String, Value: "paths", Usage: "extra host paths the command may read"},
			{Long: "workspace", Kind: cli.String, Value: "dir", Usage: "copy this directory in as the working directory"},
			{Long: "print-profile", Kind: cli.Bool, Usage: "print the Seatbelt profile or bwrap arguments instead of running"},
			sandboxFlag, unsafeFlag,
		},
		Run: runSandbox,
	}
}

func runSandbox(env *cli.Env, inv *cli.Invocation) error {
	kind, err := sandboxKind(inv)
	if err != nil {
		return err
	}
	if inv.Bool("print-profile") {
		p := sandbox.Policy{Root: "/RUN", Read: inv.List("read"), ProxyPort: 8080, Self: env.Self}
		if kind == sandbox.Bwrap {
			fmt.Fprintln(env.Stdout, sandbox.BwrapArgs(p, "/RUN/work", nil, inv.Args))
			return nil
		}
		fmt.Fprint(env.Stdout, sandbox.Profile(p))
		return nil
	}
	ctx, stop := signalContext()
	defer stop()
	o := run.ShellOptions{Sandbox: kind, Self: env.Self, Allow: inv.List("allow"), Read: inv.List("read"), Dir: inv.String("workspace"), Stdout: env.Stdout, Stderr: env.Stderr}
	code, entries, err := run.Shell(ctx, o, inv.Args)
	for _, e := range entries {
		verdict := "allowed"
		if !e.Allowed {
			verdict = "denied"
		}
		fmt.Fprintf(env.Stderr, "network: %s %s %s %s\n", e.Method, net.JoinHostPort(e.Host, strconv.Itoa(e.Port)), verdict, e.Reason)
	}
	if err != nil {
		return err
	}
	if code != 0 {
		return &cli.ExitError{Code: code}
	}
	return nil
}

func doctorCommand() *cli.Command {
	return &cli.Command{
		Name:    "doctor",
		Summary: "check the sandbox and the harnesses on this machine",
		Usage:   "doctor [flags]",
		Help: `Runs the sandbox escape probes (writing and reading your home, direct
network, the keychain) and reports which harnesses are installed, their
versions and whether credentials for them are available. It never prints
a credential.`,
		Flags: []cli.Flag{
			{Long: "model", Kind: cli.String, Value: "model", Usage: "model whose provider credentials to look for"},
			sandboxFlag, unsafeFlag,
		},
		Run: runDoctor,
	}
}

func runDoctor(env *cli.Env, inv *cli.Invocation) error {
	ctx, stop := signalContext()
	defer stop()
	failed := false
	kind, err := sandboxKind(inv)
	switch {
	case err != nil:
		return err
	case kind == sandbox.None:
		fmt.Fprintln(env.Stdout, "sandbox: none, runs are not isolated")
	default:
		failed = !doctorSandbox(ctx, env, kind)
	}
	for _, name := range harness.Builtins {
		failed = !doctorHarness(ctx, env, name, inv.String("model")) || failed
	}
	if failed {
		return &cli.ExitError{Code: 1}
	}
	return nil
}

func doctorSandbox(ctx context.Context, env *cli.Env, kind sandbox.Kind) bool {
	if err := sandbox.Available(ctx, kind); err != nil {
		fmt.Fprintf(env.Stdout, "sandbox %s: unavailable: %v\n", kind, err)
		return false
	}
	probes, err := run.SelfCheck(ctx, kind, env.Self)
	if err != nil {
		fmt.Fprintf(env.Stdout, "sandbox %s: self test failed to run: %v\n", kind, err)
		return false
	}
	ok := true
	for _, p := range probes {
		state := "blocked"
		if p.Escaped {
			state, ok = "ESCAPED", false
		}
		fmt.Fprintf(env.Stdout, "sandbox %s: %-28s %s %s\n", kind, p.Name, state, p.Detail)
	}
	return ok
}

func doctorHarness(ctx context.Context, env *cli.Env, name, model string) bool {
	h, err := harness.Get(name, nil)
	if err != nil {
		fmt.Fprintf(env.Stdout, "harness %s: %v\n", name, err)
		return false
	}
	bin, err := h.Locate(ctx)
	if err != nil {
		fmt.Fprintf(env.Stdout, "harness %s: not installed\n", name)
		return true
	}
	if model == "" {
		model = h.DefaultModel()
	}
	fmt.Fprintf(env.Stdout, "harness %s: %s, %s, model %s\n", name, bin.Version, bin.Path, cmp.Or(model, "harness default"))
	creds, err := h.Credentials(ctx, model)
	if err != nil {
		fmt.Fprintf(env.Stdout, "harness %s: no credentials: %v\n", name, err)
		return false
	}
	for k := range creds {
		fmt.Fprintf(env.Stdout, "harness %s: credentials from %s\n", name, k)
	}
	return true
}
