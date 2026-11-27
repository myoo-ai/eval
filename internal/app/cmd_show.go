package app

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/myoo-ai/eval/internal/cli"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/run"
	"github.com/myoo-ai/eval/internal/trace"
)

func showCommand() *cli.Command {
	return &cli.Command{
		Name:    "show",
		Summary: "print the transcript and grades of stored runs",
		Usage:   "show [results-dir|latest] [run-filter] [flags]",
		Help: `The filter matches run ids such as prose-advisory/omp/with/2 by substring.
Without a filter it lists the runs. Read transcripts before trusting a
score, a grader can pass or fail for the wrong reason.`,
		MaxArgs: 2,
		Flags: []cli.Flag{
			{Long: "failed", Kind: cli.Bool, Usage: "only runs that did not pass"},
			{Long: "full", Kind: cli.Bool, Usage: "print tool outputs in full instead of their first lines"},
		},
		Run: runShow,
	}
}

func runShow(env *cli.Env, inv *cli.Invocation) error {
	arg, filter := "", ""
	if len(inv.Args) > 0 {
		arg = inv.Args[0]
	}
	if len(inv.Args) > 1 {
		filter = inv.Args[1]
	}
	dir, err := resultsDir(env, arg)
	if err != nil {
		return err
	}
	res, err := run.Load(dir)
	if err != nil {
		return err
	}
	shown := 0
	for _, r := range res.Runs {
		if filter != "" && !strings.Contains(r.ID, filter) || inv.Bool("failed") && r.Status == result.StatusOK && r.Pass {
			continue
		}
		shown++
		if filter == "" {
			fmt.Fprintf(env.Stdout, "%-60s %-8s score %.2f %s\n", r.ID, r.Status, r.Score, passLabel(r))
			continue
		}
		if err := showRun(env.Stdout, dir, r, inv.Bool("full")); err != nil {
			return err
		}
	}
	if shown == 0 {
		return fmt.Errorf("no run in %s matches %q", dir, filter)
	}
	return nil
}

func passLabel(r result.Run) string {
	if r.Status != result.StatusOK {
		return r.Error
	}
	if r.Pass {
		return "pass"
	}
	return "fail"
}

func showRun(w io.Writer, dir string, r result.Run, full bool) error {
	fmt.Fprintf(w, "== %s\nstatus %s, score %.2f, %s, %.0fs, $%.4f, model %s\n", r.ID, r.Status, r.Score, passLabel(r), r.Seconds, r.Usage.CostUSD, r.Model)
	if r.Error != "" {
		fmt.Fprintf(w, "note: %s\n", r.Error)
	}
	for i, t := range r.Tries {
		fmt.Fprintf(w, "try %d: score %.2f, pass %v, %.0fs, tokens in %d out %d", i+1, t.Score, t.Pass, t.Seconds, t.Usage.In(), t.Usage.Out())
		if t.Limit != "" {
			fmt.Fprintf(w, ", hit the %s limit", t.Limit)
		}
		fmt.Fprintln(w)
	}
	if r.Lines.Files > 0 {
		fmt.Fprintf(w, "diff: %d files, +%d -%d lines, in %s\n", r.Lines.Files, r.Lines.Added, r.Lines.Removed, filepath.Join(run.RunDir(dir, r), run.DiffFile))
	}
	if len(r.Skills) > 0 {
		fmt.Fprintf(w, "skills loaded: %s\n", strings.Join(r.Skills, ", "))
	}
	if len(r.Denied) > 0 {
		fmt.Fprintf(w, "denied hosts: %s\n", strings.Join(r.Denied, ", "))
	}
	data, err := os.ReadFile(filepath.Join(run.RunDir(dir, r), "trace.json"))
	if err == nil {
		var t trace.Trace
		if err := json.Unmarshal(data, &t); err != nil {
			return fmt.Errorf("parse trace of %s: %w", r.ID, err)
		}
		printTrace(w, &t, full)
	}
	fmt.Fprintln(w, "-- grades")
	for _, g := range r.Grades {
		fmt.Fprintf(w, "  %-5s %-8s %s: %s\n", g.Status, g.Dimension, g.Name, g.Detail)
	}
	fmt.Fprintln(w)
	return nil
}

func printTrace(w io.Writer, t *trace.Trace, full bool) {
	fmt.Fprintln(w, "-- transcript")
	ti := 0
	for _, m := range t.Messages {
		for ti < len(t.Tools) && !t.Tools[ti].Time.After(m.Time) {
			printTool(w, t.Tools[ti], full)
			ti++
		}
		fmt.Fprintf(w, "[%s] %s\n", m.Role, m.Text)
	}
	for ; ti < len(t.Tools); ti++ {
		printTool(w, t.Tools[ti], full)
	}
}

func printTool(w io.Writer, c trace.ToolCall, full bool) {
	fmt.Fprintf(w, "  > %s %s\n", c.Name, oneLine(c.InputText(), 300))
	out := c.Output
	if !full {
		lines := strings.Split(out, "\n")
		if len(lines) > 6 {
			out = strings.Join(lines[:6], "\n") + fmt.Sprintf("\n... %d more lines", len(lines)-6)
		}
	}
	if out != "" {
		fmt.Fprintf(w, "    %s\n", strings.ReplaceAll(out, "\n", "\n    "))
	}
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
