package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/myoo-ai/eval/internal/cli"
	"github.com/myoo-ai/eval/internal/report"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/run"
	"github.com/myoo-ai/eval/internal/suite"
)

func runCommand() *cli.Command {
	return &cli.Command{
		Name:    "run",
		Summary: "run the suite's cases in each arm and report the deltas",
		Usage:   "run [suite-dir] [flags]",
		Help: `Arms decide what the agent gets installed. The first arm is the one under
test, the others are baselines it is compared with:
  with             the install section of eval.yml (default)
  none             nothing installed (default baseline)
  preloaded        installed, and the case's skills are put in front of the prompt
  without:<skill>  everything except one skill
  only:<skill>     one skill and no other
  ref:<git-ref>    the install section as it was at a git ref

Each harness runs Claude Sonnet 5.5 unless eval.yml or --model pins
another model. A run that fails gets the case's retry prompt in the same
session, up to the case's tries (3 by default).

Judge graders ask the --judge harness. Without it, the first of omp,
claude, pi, codex and antigravity that is installed and has credentials
answers them.

Exit codes are 0 when every run finished, 1 when a case fell below
--threshold, 3 when the budget or an interrupt stopped the run early, and
4 when runs failed for reasons outside the agent's control.`,
		MaxArgs: 1,
		Flags: []cli.Flag{
			{Long: "case", Kind: cli.String, Value: "globs", Usage: "only cases whose name matches, comma separated"},
			{Long: "tag", Kind: cli.String, Value: "tags", Usage: "only cases with one of these tags"},
			{Long: "harness", Kind: cli.String, Value: "names", Usage: "harnesses to run, such as claude,omp"},
			{Long: "model", Kind: cli.String, Value: "model", Usage: "model for every harness, or claude=<model>,omp=<model>"},
			{Long: "arm", Kind: cli.String, Value: "arms", Usage: "arms to compare, the first is the treatment"},
			{Long: "runs", Kind: cli.String, Value: "n", Usage: "runs per case and arm, overriding the suite"},
			{Long: "jobs", Short: "j", Kind: cli.String, Value: "n", Usage: "runs at the same time"},
			{Long: "max-cost", Kind: cli.String, Value: "usd", Usage: "stop starting runs once this much was spent"},
			{Long: "out", Kind: cli.String, Value: "dir", Usage: "results root, default <suite>/results"},
			{Long: "resume", Kind: cli.String, Value: "dir", Usage: "continue a results directory (or latest), reusing finished runs"},
			{Long: "retry", Kind: cli.Bool, Usage: "with --resume, run again the runs that ended in an error"},
			{Long: "failing", Kind: cli.String, Value: "dir", Usage: "only cases that failed in that results directory (or latest)"},
			{Long: "threshold", Kind: cli.String, Value: "0..1", Usage: "exit 1 when a case's pass rate in the first arm is lower"},
			{Long: "junit", Kind: cli.String, Value: "file", Usage: "also write a JUnit XML report"},
			{Long: "keep", Kind: cli.Bool, Usage: "keep the sandbox directories for debugging"},
			{Long: "verbose", Short: "v", Kind: cli.Bool, Usage: "print each agent's tool calls, messages and grades as they happen"},
			judgeFlag, judgeModelFlag, sandboxFlag, unsafeFlag,
		},
		Run: runRun,
	}
}

func runRun(env *cli.Env, inv *cli.Invocation) error {
	s, err := loadSuite(env, inv.Args)
	if err != nil {
		return err
	}
	opts, err := runOptions(env, inv, s)
	if err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()
	res, dir, err := run.Run(ctx, opts)
	if res == nil {
		return err
	}
	rep := report.Build(res)
	if werr := writeReports(env, inv, rep, dir); werr != nil && err == nil {
		err = werr
	}
	if err != nil {
		return err
	}
	return exitFor(env, inv, rep, res)
}

func runOptions(env *cli.Env, inv *cli.Invocation, s *suite.Suite) (run.Options, error) {
	kind, err := sandboxKind(inv)
	if err != nil {
		return run.Options{}, err
	}
	names, err := harnesses(inv, s)
	if err != nil {
		return run.Options{}, err
	}
	opts := run.Options{
		Suite: s, Cases: inv.List("case"), Tags: inv.List("tag"), Harnesses: names,
		Models: models(inv.String("model"), names), Arms: s.Arms, Sandbox: kind, Keep: inv.Bool("keep"),
		Self: env.Self, Version: env.Version, Log: env.Stderr, Retry: inv.Bool("retry"), MaxCost: s.MaxCost, Jobs: s.Jobs,
		Judge: inv.String("judge"), JudgeModel: inv.String("judge-model"), Verbose: inv.Bool("verbose"),
	}
	if arms := inv.List("arm"); len(arms) > 0 {
		opts.Arms = arms
	}
	if opts.Runs, err = intFlag(inv, "runs"); err != nil {
		return opts, err
	}
	if n, err := intFlag(inv, "jobs"); err != nil {
		return opts, err
	} else if n > 0 {
		opts.Jobs = n
	}
	if c, err := floatFlag(inv, "max-cost"); err != nil {
		return opts, err
	} else if c > 0 {
		opts.MaxCost = c
	}
	opts.Out = inv.String("out")
	if opts.Out == "" {
		opts.Out = run.ResultsRoot(s.Dir)
	}
	if inv.Has("resume") {
		if opts.Out, err = resultsIn(env, opts.Out, inv.String("resume")); err != nil {
			return opts, err
		}
		opts.Resume = true
	}
	if inv.Has("failing") {
		if opts.Failing, err = resultsIn(env, run.ResultsRoot(s.Dir), inv.String("failing")); err != nil {
			return opts, err
		}
	}
	return opts, nil
}

// resultsIn resolves "latest" against root and other values as paths.
func resultsIn(env *cli.Env, root, arg string) (string, error) {
	if arg == "" || arg == "latest" {
		return run.Latest(root)
	}
	if filepath.IsAbs(arg) {
		return arg, nil
	}
	return filepath.Join(env.Dir, arg), nil
}

func writeReports(env *cli.Env, inv *cli.Invocation, rep *report.Report, dir string) error {
	if err := report.Text(env.Stdout, rep); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, run.ReportFile), rep, report.Markdown); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "\nresults: %s\n", dir)
	if path := inv.String("junit"); path != "" {
		return writeFile(path, rep, report.JUnit)
	}
	return nil
}

// writeFile renders a report into path.
func writeFile(path string, rep *report.Report, render func(io.Writer, *report.Report) error) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := render(f, rep); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// exitFor turns the results into the exit code. A partial run wins over
// errors, which win over a failed threshold.
func exitFor(env *cli.Env, inv *cli.Invocation, rep *report.Report, res *result.Results) error {
	if res.Partial != "" {
		fmt.Fprintf(env.Stderr, "partial: %s\n", res.Partial)
		return &cli.ExitError{Code: ExitPartial}
	}
	errored := 0
	for _, r := range res.Runs {
		if r.Status == result.StatusError {
			errored++
		}
	}
	if errored > 0 {
		fmt.Fprintf(env.Stderr, "%d runs ended in an error, see the run_errors in results.json\n", errored)
		return &cli.ExitError{Code: ExitErrors}
	}
	threshold, err := floatFlag(inv, "threshold")
	if err != nil || threshold == 0 {
		return err
	}
	failed := 0
	for _, c := range rep.Cells {
		if c.Arm == res.Arms[0] && c.Scored > 0 && c.PassRate < threshold {
			fmt.Fprintf(env.Stderr, "below threshold: %s on %s passed %.0f%% of runs\n", c.Case, c.Harness, 100*c.PassRate)
			failed++
		}
	}
	if failed > 0 {
		return &cli.ExitError{Code: 1}
	}
	return nil
}
