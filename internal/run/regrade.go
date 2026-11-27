package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/myoo-ai/eval/internal/grade"
	"github.com/myoo-ai/eval/internal/netproxy"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/snapshot"
	"github.com/myoo-ai/eval/internal/stub"
	"github.com/myoo-ai/eval/internal/suite"
	"github.com/myoo-ai/eval/internal/trace"
)

// Regrade grades stored runs again with the suite's current graders,
// without running any agent. Run graders and judges still run, in the
// sandbox, on the stored workspaces of each run's last try.
func Regrade(ctx context.Context, opts Options, dir string) (*result.Results, error) {
	res, err := Load(dir)
	if err != nil {
		return nil, err
	}
	r := &Runner{opts: opts, s: opts.Suite, kind: opts.Sandbox, log: opts.Log, out: dir, res: res}
	if r.log == nil {
		r.log = io.Discard
	}
	if r.tmp, err = workDir("myoo-eval-"); err != nil {
		return nil, err
	}
	defer func() {
		if err := r.close(); err != nil {
			fmt.Fprintf(r.log, "warning: %v\n", err)
		}
	}()
	if err := r.setupJudge(ctx); err != nil {
		return nil, err
	}
	cases := map[string]*suite.Case{}
	for _, c := range r.s.Cases {
		cases[c.Name] = c
	}
	for i := range res.Runs {
		run := &res.Runs[i]
		c, ok := cases[run.Case]
		if !ok || run.Status != result.StatusOK {
			continue
		}
		passed := run.Pass
		if err := r.regradeRun(ctx, c, run); err != nil {
			return nil, fmt.Errorf("regrade %s: %w", run.ID, err)
		}
		fmt.Fprintf(r.log, "regraded %s: score %.2f\n", run.ID, run.Score)
		if passed && !run.Pass && len(run.Tries) < c.Tries {
			fmt.Fprintf(r.log, "warning: %s stopped after try %d because it passed the old graders, run it again to see what retries would do\n", run.ID, len(run.Tries))
		}
	}
	res.CostUSD += r.spentNow()
	if err := r.writeJSON(filepath.Join(dir, ResultsFile), res); err != nil {
		return nil, err
	}
	return res, nil
}

func (r *Runner) regradeRun(ctx context.Context, c *suite.Case, run *result.Run) error {
	dir := RunDir(r.out, *run)
	var t trace.Trace
	if err := readJSON(filepath.Join(dir, "trace.json"), &t); err != nil {
		return err
	}
	var changes snapshot.Changes
	var calls []stub.Call
	var network []netproxy.Entry
	for name, v := range map[string]any{"changes.json": &changes, "commands.json": &calls, "network.json": &network} {
		if err := readJSON(filepath.Join(dir, name), v); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	diff, lines, err := workspaceDiff(ctx, dir)
	if err != nil {
		return err
	}
	dirs := gradeDirs{original: filepath.Join(dir, OriginalDir), modified: filepath.Join(dir, ModifiedDir), eval: c.EvalPath()}
	in := &grade.Input{
		Case: c, Arm: run.Arm, Installed: r.res.ArmInfo[run.Arm].Skills, Trace: &t, Commands: calls,
		Network: network, Work: dirs.modified, Changes: changes, Diff: diff, Lines: lines, Limit: run.Limit,
		Runner: r.graderRunner(dirs, r.agentEnv(&job{c: c})), Judge: r.judgeOrNil(),
	}
	run.Grades = grade.Grade(ctx, in)
	run.Score, run.Pass, run.Dimensions = grade.Score(run.Grades)
	run.Lines = lines
	if n := len(run.Tries); n > 0 {
		run.Tries[n-1].Score, run.Tries[n-1].Pass = run.Score, run.Pass
	}
	return r.writeJSON(filepath.Join(dir, runFile), run)
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}
