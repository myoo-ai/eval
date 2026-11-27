// Package app wires the myoo-eval commands to the packages that do the
// work.
package app

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/myoo-ai/eval/internal/cli"
	"github.com/myoo-ai/eval/internal/harness"
	"github.com/myoo-ai/eval/internal/run"
	"github.com/myoo-ai/eval/internal/sandbox"
	"github.com/myoo-ai/eval/internal/suite"
)

// Exit codes besides 0, 1 (failed checks or thresholds) and 2 (usage).
const (
	ExitPartial = 3
	ExitErrors  = 4
)

// Commands lists the subcommands in help order.
func Commands() []*cli.Command {
	return []*cli.Command{
		runCommand(),
		checkCommand(),
		reportCommand(),
		gradeCommand(),
		showCommand(),
		verifyCommand(),
		sandboxCommand(),
		doctorCommand(),
		initCommand(),
	}
}

// Run executes one command line and returns the exit code.
func Run(args []string, env *cli.Env) int {
	return cli.Dispatch(Commands(), args, env)
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func loadSuite(env *cli.Env, args []string) (*suite.Suite, error) {
	target := env.Dir
	if len(args) > 0 {
		target = args[0]
		if !filepath.IsAbs(target) {
			target = filepath.Join(env.Dir, target)
		}
	}
	file, err := suite.Find(target)
	if err != nil {
		return nil, err
	}
	return suite.Load(file)
}

var sandboxFlag = cli.Flag{Long: "sandbox", Kind: cli.String, Value: "kind", Default: "auto", Usage: "auto, seatbelt (macOS), bwrap (Linux) or none"}
var unsafeFlag = cli.Flag{Long: "unsafe-no-sandbox", Kind: cli.Bool, Usage: "allow --sandbox none, which lets the agent read and change your files"}
var judgeFlag = cli.Flag{Long: "judge", Kind: cli.String, Value: "harness", Usage: "harness that answers judge graders, default the first ready of omp, claude, pi, codex, antigravity"}
var judgeModelFlag = cli.Flag{Long: "judge-model", Kind: cli.String, Value: "model", Usage: "model of the judge harness, default Claude Sonnet 5.5 where it can run it"}

func sandboxKind(inv *cli.Invocation) (sandbox.Kind, error) {
	switch v := inv.String("sandbox"); v {
	case "", "auto":
		k := sandbox.Default()
		if k == sandbox.None {
			return "", cli.Usagef("no sandbox is available on this platform, pass --sandbox none --unsafe-no-sandbox to run without one")
		}
		return k, nil
	case string(sandbox.None):
		if !inv.Bool("unsafe-no-sandbox") {
			return "", cli.Usagef("--sandbox none gives the agent your files and network, confirm with --unsafe-no-sandbox")
		}
		return sandbox.None, nil
	case string(sandbox.Seatbelt), string(sandbox.Bwrap):
		return sandbox.Kind(v), nil
	default:
		return "", cli.Usagef("unknown sandbox %q, use auto, seatbelt, bwrap or none", v)
	}
}

// harnesses takes the harness list from the flag, else from the suite,
// else every built-in harness found on PATH.
func harnesses(inv *cli.Invocation, s *suite.Suite) ([]string, error) {
	if list := inv.List("harness"); len(list) > 0 {
		return list, nil
	}
	if len(s.Harnesses) > 0 {
		return s.Harnesses, nil
	}
	if found := harness.Installed(); len(found) > 0 {
		return found, nil
	}
	return nil, cli.Usagef("no harness found on PATH, install one of %s, or define one under harness in eval.yml", strings.Join(harness.Builtins, ", "))
}

// models reads --model, either one model for every harness or a list of
// harness=model pairs.
func models(value string, names []string) map[string]string {
	out := map[string]string{}
	if value == "" {
		return out
	}
	if !strings.Contains(value, "=") {
		for _, h := range names {
			out[h] = value
		}
		return out
	}
	for _, pair := range strings.Split(value, ",") {
		if h, m, ok := strings.Cut(strings.TrimSpace(pair), "="); ok {
			out[h] = m
		}
	}
	return out
}

func intFlag(inv *cli.Invocation, name string) (int, error) {
	v := inv.String(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, cli.Usagef("--%s needs a whole number, got %q", name, v)
	}
	return n, nil
}

func floatFlag(inv *cli.Invocation, name string) (float64, error) {
	v := inv.String(name)
	if v == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 {
		return 0, cli.Usagef("--%s needs a non-negative number, got %q", name, v)
	}
	return f, nil
}

// resultsDir resolves a results directory argument, where "latest" or no
// argument means the newest results of the suite in the current directory.
func resultsDir(env *cli.Env, arg string) (string, error) {
	if arg != "" && arg != "latest" {
		if filepath.IsAbs(arg) {
			return arg, nil
		}
		return filepath.Join(env.Dir, arg), nil
	}
	file, err := suite.Find(env.Dir)
	if err != nil {
		return "", fmt.Errorf("pass a results directory, or run this inside a suite: %w", err)
	}
	return run.Latest(run.ResultsRoot(filepath.Dir(file)))
}
