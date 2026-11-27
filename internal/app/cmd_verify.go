package app

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/myoo-ai/eval/internal/cli"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/run"
	"github.com/myoo-ai/eval/internal/suite"
)

func verifyCommand() *cli.Command {
	return &cli.Command{
		Name:    "verify",
		Summary: "grade a workspace you prepared against a case, without running an agent",
		Usage:   "verify <case> [solution-dir] [flags]",
		Help: `Runs the file, run and diff graders of a task case in the sandbox, the way
they run after an agent. Without a solution directory they grade the
case's untouched workspace, where every outcome grader that checks the
result should fail. With one, they grade that directory as the final
workspace, where a good solution should pass every grader. Graders that
read the transcript or stub calls need an agent run and are skipped.
Judge graders run only with --judge.

Exit code 1 means an outcome grader passed the untouched workspace, or a
grader failed the solution.`,
		MinArgs: 1,
		MaxArgs: 2,
		Flags: []cli.Flag{
			{Long: "suite", Kind: cli.String, Value: "dir", Usage: "suite directory, default ./evals or the current directory"},
			judgeFlag, judgeModelFlag, sandboxFlag, unsafeFlag,
		},
		Run: runVerify,
	}
}

func runVerify(env *cli.Env, inv *cli.Invocation) error {
	var target []string
	if dir := inv.String("suite"); dir != "" {
		target = []string{dir}
	}
	s, err := loadSuite(env, target)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(s.Cases, func(c *suite.Case) bool { return c.Name == inv.Args[0] })
	if i < 0 {
		return cli.Usagef("no case named %q in %s", inv.Args[0], s.File)
	}
	solution := ""
	if len(inv.Args) > 1 {
		solution = inv.Args[1]
		if !filepath.IsAbs(solution) {
			solution = filepath.Join(env.Dir, solution)
		}
	}
	kind, err := sandboxKind(inv)
	if err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()
	opts := run.Options{Suite: s, Sandbox: kind, Self: env.Self, Log: env.Stderr, Judge: inv.String("judge"), JudgeModel: inv.String("judge-model")}
	grades, err := run.Verify(ctx, opts, s.Cases[i], solution)
	if err != nil {
		return err
	}
	return reportVerify(env, grades, solution == "")
}

// reportVerify prints the grades. A grader that errs is broken, so it
// fails verification of either workspace. The untouched workspace must
// fail at least one outcome grader, since guards such as "tests still
// pass" pass there on purpose. A solution must fail no grader.
func reportVerify(env *cli.Env, grades []result.Grade, untouched bool) error {
	ranOutcome, failedOutcome, errored, failed := 0, 0, 0, 0
	for _, g := range grades {
		mark := " "
		switch g.Status {
		case result.GradeError:
			mark = "!"
			errored++
		case result.GradeFail:
			if g.Dimension == suite.DimOutcome {
				failedOutcome++
			}
			if !untouched {
				mark = "!"
				failed++
			}
		}
		if g.Dimension == suite.DimOutcome && g.Status != result.GradeNA && g.Status != result.GradeError {
			ranOutcome++
		}
		fmt.Fprintf(env.Stdout, "%s %-5s %-8s %s: %s\n", mark, g.Status, g.Dimension, g.Name, g.Detail)
	}
	switch {
	case errored > 0:
		fmt.Fprintf(env.Stdout, "%d graders are broken and could not grade (marked !)\n", errored)
	case ranOutcome == 0:
		fmt.Fprintln(env.Stdout, "no outcome grader of this case runs without an agent, check it with a real run (and --judge for its judge graders)")
		return nil
	case untouched && failedOutcome == 0:
		fmt.Fprintln(env.Stdout, "the untouched workspace passes every outcome grader, so the case passes when the agent does nothing")
	case untouched:
		fmt.Fprintf(env.Stdout, "ok, the untouched workspace fails %d outcome graders\n", failedOutcome)
		return nil
	case failed > 0:
		fmt.Fprintf(env.Stdout, "%d graders fail the solution (marked !)\n", failed)
	default:
		fmt.Fprintln(env.Stdout, "ok, the solution passes every grader")
		return nil
	}
	return &cli.ExitError{Code: 1}
}
