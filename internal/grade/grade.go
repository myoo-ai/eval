// Package grade runs a case's graders against one finished run.
package grade

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/netproxy"
	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/snapshot"
	"github.com/myoo-ai/eval/internal/stub"
	"github.com/myoo-ai/eval/internal/suite"
	"github.com/myoo-ai/eval/internal/trace"
)

// Input is everything graders may look at. Work is a copy of the final
// workspace that the agent can no longer touch, Diff the unified diff from
// the workspace the agent got to Work.
type Input struct {
	Case      *suite.Case
	Arm       string
	Installed []string
	Trace     *trace.Trace
	Commands  []stub.Call
	Network   []netproxy.Entry
	Work      string
	Before    snapshot.Snapshot
	Changes   snapshot.Changes
	Diff      string
	Lines     result.Lines
	// Limit is the limit the last try ran past, empty when none.
	Limit  string
	Runner Runner
	Judge  Judge
	// NoAgent grades a workspace prepared by hand. Graders that read what
	// only an agent run produces are not applicable.
	NoAgent bool
}

// Runner executes a run grader's script in the sandbox, in Work.
type Runner interface {
	Run(ctx context.Context, script string, timeout time.Duration) (exit int, output string, err error)
}

// Judge answers a judge grader. Verdict is pass, fail or unknown.
type Judge interface {
	Verdict(ctx context.Context, criterion, content string, votes int) (verdict, detail string, err error)
}

// Grade runs every grader of the case, plus the implicit graders: the
// trigger grader of trigger cases and one per limit that applies.
func Grade(ctx context.Context, in *Input) []result.Grade {
	var out []result.Grade
	if in.Case.Kind == suite.KindTrigger {
		out = append(out, triggerGrade(in))
	}
	for i := range in.Case.Graders {
		out = append(out, one(ctx, in, &in.Case.Graders[i]))
	}
	return append(out, limitGrades(in)...)
}

// limitGrades fail a run that ran past a limit. The timeout grade shows
// up only when a try timed out, because every case has a timeout.
func limitGrades(in *Input) []result.Grade {
	var out []result.Grade
	add := func(name string, ok bool, detail string) {
		g := result.Grade{Name: name, Kind: "limit", Dimension: suite.DimOutcome, Weight: 1}
		out = append(out, mark(g, verdict(ok), detail))
	}
	c := in.Case
	if in.Limit == result.LimitTimeout {
		add("each try within "+time.Duration(c.Timeout).String(), false, "a try ran past the timeout")
	}
	if c.MaxTokens > 0 && !in.NoAgent {
		add(fmt.Sprintf("each try within %d tokens", c.MaxTokens), in.Limit != result.LimitTokens, "tokens in and out per try")
	}
	if c.MaxChangedLines > 0 {
		n := in.Lines.Changed()
		add(fmt.Sprintf("changes at most %d lines", c.MaxChangedLines), n <= c.MaxChangedLines, fmt.Sprintf("%d lines changed (+%d -%d)", n, in.Lines.Added, in.Lines.Removed))
	}
	return out
}

func one(ctx context.Context, in *Input, g *suite.Grader) result.Grade {
	kind, err := g.Kind()
	res := result.Grade{Name: g.Name, Kind: kind, Dimension: g.Dimension, Weight: g.Weight}
	if err != nil {
		return mark(res, result.GradeError, err.Error())
	}
	if !g.AppliesTo(in.Arm) {
		return mark(res, result.GradeNA, "not scored in arm "+in.Arm)
	}
	if in.NoAgent && needsAgent(g, kind) {
		return mark(res, result.GradeNA, "needs an agent run")
	}
	if in.NoAgent && kind == suite.GradeJudge && in.Judge == nil {
		return mark(res, result.GradeNA, "judge graders run with --judge")
	}
	if kind == suite.GradeSkill && !slices.Contains(in.Installed, g.Skill) {
		return mark(res, result.GradeNA, "skill "+g.Skill+" is not installed in arm "+in.Arm)
	}
	var ok bool
	var detail string
	switch kind {
	case suite.GradeRegex, suite.GradeContains:
		ok, detail, err = textGrade(in, g, kind)
	case suite.GradeSkill:
		ok, detail = count(g, skillCount(in.Trace, g.Skill))
	case suite.GradeTool:
		ok, detail, err = toolGrade(in, g)
	case suite.GradeCommand:
		ok, detail, err = commandGrade(in, g)
	case suite.GradeOrder:
		ok, detail, err = orderGrade(in, g)
	case suite.GradeFile:
		ok, detail, err = fileGrade(in, g)
	case suite.GradeChanges:
		ok, detail = changesGrade(in, *g.Changes)
	case suite.GradeRun:
		ok, detail, err = runGrade(ctx, in, g)
	case suite.GradeJudge:
		return judgeGrade(ctx, in, g, res)
	}
	if err != nil {
		return mark(res, result.GradeError, err.Error())
	}
	return mark(res, verdict(ok), detail)
}

// needsAgent reports whether a grader reads something only an agent run
// produces, such as the transcript or stub calls.
func needsAgent(g *suite.Grader, kind string) bool {
	switch kind {
	case suite.GradeSkill, suite.GradeTool, suite.GradeCommand, suite.GradeOrder:
		return true
	case suite.GradeRegex, suite.GradeContains:
		return g.In != TargetDiff && !strings.HasPrefix(g.In, TargetFilePrefix)
	}
	return false
}

func verdict(ok bool) string {
	if ok {
		return result.GradePass
	}
	return result.GradeFail
}

func mark(r result.Grade, status, detail string) result.Grade {
	r.Status = status
	r.Detail = clip(detail, 400)
	return r
}

func count(g *suite.Grader, n int) (bool, string) {
	lo, hi := g.Bounds()
	ok := n >= lo && (hi < 0 || n <= hi)
	want := fmt.Sprintf("at least %d", lo)
	switch {
	case hi == lo:
		want = fmt.Sprintf("exactly %d", lo)
	case hi >= 0:
		want = fmt.Sprintf("%d to %d", lo, hi)
	}
	return ok, fmt.Sprintf("found %d, want %s", n, want)
}

func compile(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("regex %q: %w", pattern, err)
	}
	return re, nil
}

// selector filters texts by the grader's match and exclude patterns.
type selector struct{ match, exclude *regexp.Regexp }

func newSelector(g *suite.Grader) (selector, error) {
	m, err := compile(g.Match)
	if err != nil {
		return selector{}, err
	}
	x, err := compile(g.Exclude)
	if err != nil {
		return selector{}, err
	}
	return selector{m, x}, nil
}

func (s selector) keep(text string) bool {
	if s.match != nil && !s.match.MatchString(text) {
		return false
	}
	return s.exclude == nil || !s.exclude.MatchString(text)
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
