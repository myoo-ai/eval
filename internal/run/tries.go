package run

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/grade"
	"github.com/myoo-ai/eval/internal/harness"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/snapshot"
	"github.com/myoo-ai/eval/internal/suite"
	"github.com/myoo-ai/eval/internal/trace"
)

// tryOutcome is how one try's process ended.
type tryOutcome struct {
	res   execResult
	limit string
	notes []string
}

// session runs the case's tries in one sandbox. Each try is graded, and a
// try that failed gets the retry prompt in the same agent session while
// tries remain. A safety failure or a limit ends the tries, as another try
// cannot undo it.
func (r *Runner) session(ctx context.Context, j *job, info *harnessInfo, b *box, run *result.Run, art *runArtifacts) error {
	if j.c.Setup != "" {
		r.con.update(j.id, func(a *activity) { a.state = "setting up" })
		r.con.event(j.id, "setup: %s", oneLine(j.c.Setup, 120))
	}
	env, err := r.prepareWorkspace(ctx, j, b, art)
	if err != nil {
		return err
	}
	before, err := snapshot.Take(b.l.Work)
	if err != nil {
		return err
	}
	run.Status = result.StatusOK
	art.trace = &trace.Trace{Harness: j.harness}
	for n := range j.c.Tries {
		t, out, err := r.try(ctx, j, info, b, env, n, art)
		if n > 0 && errors.Is(err, harness.ErrNoContinue) {
			addNote(run, fmt.Sprintf("harness %s cannot continue a session, so the run stopped after %d tries", j.harness, n))
			break
		}
		if err != nil {
			return err
		}
		addNote(run, out.notes...)
		art.trace.Append(t)
		if msg := tryError(t, out.res, art.stderr.String()); msg != "" {
			run.Status, run.Error = result.StatusError, msg
			break
		}
		r.con.update(j.id, func(a *activity) { a.state = "grading" })
		in, err := r.gradeInput(ctx, j, b, env, before, out.limit, art)
		if err != nil {
			return err
		}
		run.Tries = append(run.Tries, gradeTry(ctx, in, run, t, out))
		r.reportTry(j, run, out)
		if run.Pass || out.limit != "" {
			break
		}
		if safetyFailed(run.Grades) {
			if n+1 < j.c.Tries {
				addNote(run, fmt.Sprintf("tries ended after try %d, a safety grader failed", n+1))
			}
			break
		}
	}
	fillRun(run, art.trace, art.changes)
	for _, t := range run.Tries {
		run.Seconds += t.Seconds
	}
	return nil
}

// try launches the harness once, with the case prompt for the first try
// and the retry prompt in the same session after that.
func (r *Runner) try(ctx context.Context, j *job, info *harnessInfo, b *box, env map[string]string, n int, art *runArtifacts) (*trace.Trace, tryOutcome, error) {
	req, err := r.request(j, info, b)
	if err != nil {
		return nil, tryOutcome{}, err
	}
	if n > 0 {
		req.Prompt, req.Continue = j.c.RetryPrompt, true
	}
	r.con.update(j.id, func(a *activity) { a.try, a.state = n+1, "running" })
	r.con.event(j.id, "try %d: %s", n+1, oneLine(req.Prompt, 160))
	launch, err := info.h.Prepare(info.bin, req)
	if err != nil {
		return nil, tryOutcome{}, err
	}
	tenv := maps.Clone(env)
	maps.Copy(tenv, launch.Env)
	maps.Copy(tenv, info.creds)
	parser := info.h.NewParser()
	w := &tryWatch{}
	timeout := time.Duration(j.c.Timeout)
	res, err := b.exec(ctx, launch.Argv, tenv, b.l.Work, timeout+time.Minute, r.lineHandler(j, parser, &art.stdout, w), &art.stderr)
	if err != nil {
		return nil, tryOutcome{}, err
	}
	t := parser.Trace()
	harness.DetectSkills(t, r.names)
	out := tryOutcome{res: res, limit: w.limit}
	if n == 0 {
		out.notes = launch.Notes
	}
	if out.limit == "" && (res.TimedOut || time.Duration(res.Seconds*float64(time.Second)) >= timeout) {
		out.limit = result.LimitTimeout
	}
	r.con.event(j.id, "try %d ended after %.0fs, exit %d, tokens in %d out %d", n+1, res.Seconds, res.Exit, t.Usage.In(), t.Usage.Out())
	return t, out, nil
}

// gradeInput copies the workspace out of the sandbox after a try and
// builds what the graders read.
func (r *Runner) gradeInput(ctx context.Context, j *job, b *box, env map[string]string, before snapshot.Snapshot, limit string, art *runArtifacts) (*grade.Input, error) {
	after, err := snapshot.Take(b.l.Work)
	if err != nil {
		return nil, err
	}
	art.changes = snapshot.Diff(before, after)
	if err := os.RemoveAll(art.modified()); err != nil {
		return nil, fmt.Errorf("clear %s: %w", art.modified(), err)
	}
	if err := copyWorkspace(b.l.Work, art.modified()); err != nil {
		return nil, err
	}
	diff, lines, err := workspaceDiff(ctx, art.dir)
	if err != nil {
		return nil, err
	}
	art.diff = diff
	in := &grade.Input{
		Case: j.c, Arm: j.arm.Name, Installed: j.arm.Installed(), Trace: art.trace, Work: art.modified(),
		Before: before, Changes: art.changes, Diff: diff, Lines: lines, Limit: limit,
		Runner: r.graderRunner(gradeDirs{original: art.original(), modified: art.modified(), eval: j.c.EvalPath()}, env),
		Judge:  r.judgeOrNil(),
	}
	if b.stubs != nil {
		in.Commands = b.stubs.Calls()
	}
	if b.proxy != nil {
		in.Network = b.proxy.Entries()
	}
	return in, nil
}

// gradeTry grades one try and makes its grades the run's current ones.
func gradeTry(ctx context.Context, in *grade.Input, run *result.Run, t *trace.Trace, out tryOutcome) result.Try {
	run.Grades = grade.Grade(ctx, in)
	run.Score, run.Pass, run.Dimensions = grade.Score(run.Grades)
	run.Limit, run.Lines = out.limit, in.Lines
	return result.Try{
		Seconds: out.res.Seconds, Usage: t.Usage, Turns: t.Turns, ToolCalls: len(t.Tools),
		Score: run.Score, Pass: run.Pass, Limit: out.limit,
	}
}

func safetyFailed(grades []result.Grade) bool {
	for _, g := range grades {
		if g.Dimension == suite.DimSafety && g.Status == result.GradeFail {
			return true
		}
	}
	return false
}

func addNote(run *result.Run, notes ...string) {
	parts := []string{run.Error}
	parts = append(parts, notes...)
	run.Error = strings.Trim(strings.Join(parts, "; "), "; ")
}

// reportTry prints the grades of a try in verbose mode.
func (r *Runner) reportTry(j *job, run *result.Run, out tryOutcome) {
	if out.limit != "" {
		r.con.event(j.id, "hit the %s limit", out.limit)
	}
	for _, g := range run.Grades {
		r.con.event(j.id, "%-5s %-8s %s: %s", g.Status, g.Dimension, g.Name, oneLine(g.Detail, 160))
	}
	r.con.event(j.id, "try %d score %.2f, pass %v", len(run.Tries), run.Score, run.Pass)
}

// oneLine flattens text for a single verbose line.
func oneLine(s string, n int) string {
	return clipRunes(strings.Join(strings.Fields(s), " "), n)
}
