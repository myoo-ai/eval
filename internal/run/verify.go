package run

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/myoo-ai/eval/internal/grade"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/snapshot"
	"github.com/myoo-ai/eval/internal/suite"
	"github.com/myoo-ai/eval/internal/trace"
)

// Verify grades a workspace prepared by hand against a task case, without
// an agent. The original workspace is the case's own after its setup, the
// modified one is solution, or the original again when solution is "".
// Graders that need an agent run come back not applicable, and judge
// graders run only when opts.Judge names a harness.
func Verify(ctx context.Context, opts Options, c *suite.Case, solution string) ([]result.Grade, error) {
	if c.Kind != suite.KindTask {
		return nil, fmt.Errorf("case %s is a %s case, verify grades task cases", c.Name, c.Kind)
	}
	if missing := MissingTools(opts.Suite, c); len(missing) > 0 {
		return nil, fmt.Errorf("case %s requires %s, which the sandbox PATH does not hold, so its graders cannot run here", c.Name, strings.Join(missing, ", "))
	}
	if solution != "" {
		if st, err := os.Stat(solution); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("solution %s is not a directory", solution)
		}
	}
	r := &Runner{opts: opts, s: opts.Suite, kind: opts.Sandbox, log: opts.Log}
	if r.log == nil {
		r.log = io.Discard
	}
	var err error
	if r.tmp, err = workDir("myoo-eval-verify-"); err != nil {
		return nil, err
	}
	defer func() {
		if err := r.close(); err != nil {
			fmt.Fprintf(r.log, "warning: %v\n", err)
		}
	}()
	if opts.Judge != "" {
		if err := r.setupJudge(ctx); err != nil {
			return nil, err
		}
	}
	dir := filepath.Join(r.tmp, "verify")
	art := &runArtifacts{dir: dir}
	env, err := r.verifyOriginal(ctx, c, art)
	if err != nil {
		return nil, err
	}
	src := solution
	if src == "" {
		src = art.original()
	}
	if err := copyWorkspace(src, art.modified()); err != nil {
		return nil, err
	}
	return r.verifyGrades(ctx, c, art, env)
}

// verifyOriginal builds the original workspace the way a run does, with
// the case's setup run in a sandbox.
func (r *Runner) verifyOriginal(ctx context.Context, c *suite.Case, art *runArtifacts) (map[string]string, error) {
	if err := os.MkdirAll(art.dir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", art.dir, err)
	}
	b, err := openBox(boxConfig{Kind: r.kind, Parent: r.tmp, Prefix: "setup-", Self: r.opts.Self, Read: r.s.Sandbox.Read, Mach: r.s.Sandbox.Mach, Path: r.s.Sandbox.Path})
	if err != nil {
		return nil, err
	}
	defer func() {
		// The setup box holds a copy only, the original lives in art.dir.
		_ = b.discard(nil)
	}()
	return r.prepareWorkspace(ctx, &job{c: c}, b, art)
}

func (r *Runner) verifyGrades(ctx context.Context, c *suite.Case, art *runArtifacts, env map[string]string) ([]result.Grade, error) {
	before, err := snapshot.Take(art.original())
	if err != nil {
		return nil, err
	}
	after, err := snapshot.Take(art.modified())
	if err != nil {
		return nil, err
	}
	diff, lines, err := workspaceDiff(ctx, art.dir)
	if err != nil {
		return nil, err
	}
	in := &grade.Input{
		Case: c, Arm: "verify", Trace: &trace.Trace{}, Work: art.modified(), Before: before,
		Changes: snapshot.Diff(before, after), Diff: diff, Lines: lines, NoAgent: true,
		Runner: r.graderRunner(gradeDirs{original: art.original(), modified: art.modified(), eval: c.EvalPath()}, env),
	}
	if r.judge != nil {
		in.Judge = r.judge
	}
	return grade.Grade(ctx, in), nil
}
