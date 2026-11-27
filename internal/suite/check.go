package suite

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Problem severities.
const (
	SevError   = "error"
	SevWarning = "warning"
)

// Problem is one finding of Check.
type Problem struct {
	Severity string `json:"severity"`
	Where    string `json:"where"`
	Msg      string `json:"message"`
}

func (p Problem) String() string {
	return fmt.Sprintf("%s %s: %s", p.Severity, p.Where, p.Msg)
}

var armPattern = regexp.MustCompile(`^(?:with|available|none|preloaded|(?:without|only):[A-Za-z0-9._-]+|ref:\S+)$`)

var validTargets = []string{"", "final", "transcript", "trajectory", "tools", "commands", "network", "diff"}

// Check validates the suite without running anything. skills lists the
// skill names the install section provides, manual those of them that
// only the user can invoke.
func (s *Suite) Check(skills, manual []string) []Problem {
	var out []Problem
	add := func(sev, where, format string, args ...any) {
		out = append(out, Problem{Severity: sev, Where: where, Msg: fmt.Sprintf(format, args...)})
	}
	if len(s.Cases) == 0 {
		add(SevError, s.File, "no case.yaml matches %s", strings.Join(s.CaseGlobs, ", "))
	}
	for _, a := range s.Arms {
		if !armPattern.MatchString(a) {
			add(SevError, s.File, "arm %q is not with, none, preloaded, without:<skill>, only:<skill> or ref:<git-ref>", a)
		}
	}
	out = append(out, checkStubs(s.File, s.Stubs)...)
	for _, c := range s.Cases {
		out = append(out, s.checkCase(c, skills, manual)...)
	}
	return append(out, s.checkCoverage(skills, manual)...)
}

func (s *Suite) checkCase(c *Case, skills, manual []string) []Problem {
	var out []Problem
	add := func(sev, format string, args ...any) {
		out = append(out, Problem{Severity: sev, Where: c.Name, Msg: fmt.Sprintf(format, args...)})
	}
	if strings.TrimSpace(c.Prompt) == "" {
		add(SevError, "no prompt, set prompt in case.yaml or add prompt.md")
	}
	if c.Workspace != "" {
		if st, err := os.Stat(filepath.Join(c.Dir, c.Workspace)); err != nil || !st.IsDir() {
			add(SevError, "workspace %s is not a directory", c.Workspace)
		}
	}
	for _, other := range CaseFileNames {
		if name := filepath.Base(c.File); other != name {
			if _, err := os.Stat(filepath.Join(c.Dir, other)); err == nil {
				add(SevWarning, "%s is ignored, %s wins", other, name)
			}
		}
	}
	for _, name := range c.Skills {
		if !slices.Contains(skills, name) {
			add(SevWarning, "skill %q is not in the install section", name)
		}
	}
	switch c.Kind {
	case KindTrigger:
		for _, msg := range checkExpect(c, skills, manual) {
			add(msg.Severity, "%s", msg.Msg)
		}
	case KindTask:
		if len(c.Graders) == 0 {
			add(SevError, "task case has no graders")
		}
	default:
		add(SevError, "kind %q is not task or trigger", c.Kind)
	}
	if c.Runs < DefaultRuns {
		add(SevWarning, "%d runs per arm cannot separate a skill effect from run-to-run noise, use at least %d", c.Runs, DefaultRuns)
	}
	out = append(out, checkStubs(c.Name, c.Stubs)...)
	return append(out, s.checkGraders(c, skills)...)
}

// checkExpect validates the skills a trigger case expects.
func checkExpect(c *Case, skills, manual []string) []Problem {
	var out []Problem
	add := func(sev, format string, args ...any) {
		out = append(out, Problem{Severity: sev, Msg: fmt.Sprintf(format, args...)})
	}
	switch {
	case len(c.Expect) == 0:
		add(SevError, "trigger case needs expect: <skill>, a list of skills, or none")
	case len(c.Expect) > 1 && slices.Contains(c.Expect, "none"):
		add(SevError, "expect lists none beside skills, use none alone")
	}
	if c.ExpectsNone() {
		return out
	}
	for _, sk := range c.Expect {
		switch {
		case !slices.Contains(skills, sk):
			add(SevWarning, "expected skill %q is not in the install section", sk)
		case slices.Contains(manual, sk):
			add(SevWarning, "skill %q sets disable-model-invocation, so no request loads it on its own", sk)
		case slices.Contains(c.Acceptable, sk):
			add(SevWarning, "skill %q is both expected and acceptable", sk)
		}
	}
	return out
}

func (s *Suite) checkGraders(c *Case, skills []string) []Problem {
	var out []Problem
	add := func(sev, grader, format string, args ...any) {
		out = append(out, Problem{Severity: sev, Where: c.Name + " / " + grader, Msg: fmt.Sprintf(format, args...)})
	}
	negativeOnly, judgeOnly := len(c.Graders) > 0, len(c.Graders) > 0
	for i := range c.Graders {
		g := &c.Graders[i]
		kind, err := g.Kind()
		if err != nil {
			add(SevError, g.Name, "%v", err)
			continue
		}
		for _, msg := range graderErrors(g, kind) {
			add(SevError, g.Name, "%s", msg)
		}
		if kind == GradeSkill && !slices.Contains(skills, g.Skill) {
			add(SevWarning, g.Name, "skill %q is not in the install section, the grader is never scored", g.Skill)
		}
		if g.Dimension == DimOutcome {
			negativeOnly = negativeOnly && g.Negative()
			judgeOnly = judgeOnly && kind == GradeJudge
		}
	}
	if negativeOnly && c.Kind == KindTask {
		add(SevWarning, "graders", "every outcome grader passes when the agent does nothing, add one that requires the expected result")
	}
	if judgeOnly && c.Kind == KindTask {
		add(SevWarning, "graders", "only judge graders check the outcome, add a deterministic check where the result allows one")
	}
	return out
}

func graderErrors(g *Grader, kind string) []string {
	var out []string
	check := func(label, pattern string) {
		if pattern == "" {
			return
		}
		if _, err := regexp.Compile(pattern); err != nil {
			out = append(out, fmt.Sprintf("%s %q: %v", label, pattern, err))
		}
	}
	check("match", g.Match)
	check("exclude", g.Exclude)
	switch kind {
	case GradeRegex:
		check("regex", g.Regex)
	case GradeTool:
		check("tool", g.Tool)
	case GradeOrder:
		if len(g.Order) < 2 {
			out = append(out, "order needs at least 2 steps")
		}
		for i, m := range g.Order {
			if n := countSet(m.Tool, m.Command, m.Skill); n != 1 {
				out = append(out, fmt.Sprintf("order step %d needs exactly one of tool, command or skill", i+1))
			}
			check("tool", m.Tool)
			check("match", m.Match)
		}
	}
	if !slices.Contains(validTargets, g.In) && !strings.HasPrefix(g.In, "file:") {
		out = append(out, fmt.Sprintf("in %q is not final, transcript, tools, commands, network, diff or file:<path>", g.In))
	}
	if g.Min != nil && g.Max != nil && *g.Min > *g.Max {
		out = append(out, fmt.Sprintf("min %d is above max %d", *g.Min, *g.Max))
	}
	switch kind {
	case GradeFile, GradeChanges, GradeRun, GradeOrder:
		if g.Not {
			out = append(out, fmt.Sprintf("not has no effect on %s graders, use exclude or exists: false for file contents", kind))
		}
		if g.Min != nil || g.Max != nil {
			out = append(out, fmt.Sprintf("min and max have no effect on %s graders", kind))
		}
	}
	return out
}

func checkStubs(where string, stubs map[string][]Stub) []Problem {
	var out []Problem
	for name, rules := range stubs {
		for i, r := range rules {
			for label, pattern := range map[string]string{"args": r.Args, "stdin": r.Stdin} {
				if _, err := regexp.Compile(pattern); err != nil {
					out = append(out, Problem{SevError, where, fmt.Sprintf("stub %s rule %d %s: %v", name, i+1, label, err)})
				}
			}
			if r.StdoutFile != "" {
				if _, err := os.Stat(r.StdoutFile); err != nil {
					out = append(out, Problem{SevError, where, fmt.Sprintf("stub %s rule %d: %v", name, i+1, err)})
				}
			}
		}
	}
	return out
}

// checkCoverage warns about skills the cases cannot judge. A skill needs
// task cases to show whether it helps, enough of them to detect an effect,
// and trigger cases that expect it.
func (s *Suite) checkCoverage(skills, manual []string) []Problem {
	tasks, positive, negative := map[string]int{}, map[string]int{}, 0
	for _, c := range s.Cases {
		switch {
		case c.Kind == KindTask:
			for _, sk := range c.Skills {
				tasks[sk]++
			}
		case c.ExpectsNone():
			negative++
		default:
			for _, sk := range c.Expect {
				positive[sk]++
			}
		}
	}
	var out []Problem
	for _, sk := range skills {
		where := "skill " + sk
		switch n := tasks[sk]; {
		case n == 0:
			out = append(out, Problem{SevWarning, where, "no task case lists this skill, so no run shows whether it is needed"})
		case n < 5:
			out = append(out, Problem{SevWarning, where, fmt.Sprintf("%d task cases, reports give no verdict below 5", n)})
		}
		if positive[sk] == 0 && !slices.Contains(manual, sk) {
			out = append(out, Problem{SevWarning, where, "no trigger case expects this skill"})
		}
	}
	if len(skills) > 0 && negative == 0 && len(positive) > 0 {
		out = append(out, Problem{SevWarning, s.File, "no trigger case expects none, so over-triggering goes unmeasured"})
	}
	return out
}

func countSet(values ...string) int {
	n := 0
	for _, v := range values {
		if v != "" {
			n++
		}
	}
	return n
}
