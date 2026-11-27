package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/myoo-ai/eval/internal/cli"
	"github.com/myoo-ai/eval/internal/report"
	"github.com/myoo-ai/eval/internal/run"
)

func reportCommand() *cli.Command {
	return &cli.Command{
		Name:    "report",
		Summary: "print the report of a results directory, or compare 2 of them",
		Usage:   "report [results-dir|latest] [flags]",
		MaxArgs: 1,
		Flags: []cli.Flag{
			{Long: "format", Kind: cli.String, Value: "format", Default: "text", Usage: "text, markdown, json or junit"},
			{Long: "compare", Kind: cli.String, Value: "dir", Usage: "an older results directory to diff against, regressions first"},
			{Long: "allow-drift", Kind: cli.Bool, Usage: "compare even when harness version, binary or model differ"},
		},
		Run: runReport,
	}
}

func runReport(env *cli.Env, inv *cli.Invocation) error {
	arg := ""
	if len(inv.Args) > 0 {
		arg = inv.Args[0]
	}
	dir, err := resultsDir(env, arg)
	if err != nil {
		return err
	}
	res, err := run.Load(dir)
	if err != nil {
		return err
	}
	if older := inv.String("compare"); older != "" {
		if !filepath.IsAbs(older) {
			older = filepath.Join(env.Dir, older)
		}
		old, err := run.Load(older)
		if err != nil {
			return err
		}
		diff, err := report.Compare(res, old, inv.Bool("allow-drift"))
		if err != nil {
			return fmt.Errorf("compare %s with %s: %w (pass --allow-drift to compare anyway)", dir, older, err)
		}
		if inv.String("format") == "markdown" {
			return report.DiffMarkdown(env.Stdout, diff)
		}
		return report.DiffText(env.Stdout, diff)
	}
	rep := report.Build(res)
	switch f := inv.String("format"); f {
	case "text":
		return report.Text(env.Stdout, rep)
	case "markdown":
		return report.Markdown(env.Stdout, rep)
	case "junit":
		return report.JUnit(env.Stdout, rep)
	case "json":
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	default:
		return cli.Usagef("unknown format %q, use text, markdown, json or junit", f)
	}
}

func gradeCommand() *cli.Command {
	return &cli.Command{
		Name:    "grade",
		Summary: "grade stored runs again with the current graders, without running agents",
		Usage:   "grade [results-dir|latest] [flags]",
		Help: `Reads the case definitions of the suite in the current directory (or
--suite) and grades every finished run of the results directory again.
Run graders and judges run again in the sandbox. Use it after editing a
grader instead of paying for new agent runs.`,
		MaxArgs: 1,
		Flags: []cli.Flag{
			{Long: "suite", Kind: cli.String, Value: "dir", Usage: "suite directory, default the one recorded in the results"},
			judgeFlag, judgeModelFlag, sandboxFlag, unsafeFlag,
		},
		Run: runGrade,
	}
}

func runGrade(env *cli.Env, inv *cli.Invocation) error {
	arg := ""
	if len(inv.Args) > 0 {
		arg = inv.Args[0]
	}
	dir, err := resultsDir(env, arg)
	if err != nil {
		return err
	}
	prev, err := run.Load(dir)
	if err != nil {
		return err
	}
	suiteDir := inv.String("suite")
	if suiteDir == "" {
		suiteDir = prev.SuiteDir
	}
	s, err := loadSuite(env, []string{suiteDir})
	if err != nil {
		return err
	}
	kind, err := sandboxKind(inv)
	if err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()
	opts := run.Options{Suite: s, Sandbox: kind, Self: env.Self, Log: env.Stderr, Judge: inv.String("judge"), JudgeModel: inv.String("judge-model")}
	res, err := run.Regrade(ctx, opts, dir)
	if err != nil {
		return err
	}
	rep := report.Build(res)
	if err := writeFile(filepath.Join(dir, run.ReportFile), rep, report.Markdown); err != nil {
		return err
	}
	return report.Text(env.Stdout, rep)
}
