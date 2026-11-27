package grade

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/myoo-ai/eval/internal/result"
	"github.com/myoo-ai/eval/internal/suite"
)

// Targets name the text that text graders and judges read.
const (
	TargetFinal      = "final"
	TargetTranscript = "transcript"
	TargetTools      = "tools"
	TargetCommands   = "commands"
	TargetNetwork    = "network"
	TargetDiff       = "diff"
	TargetFilePrefix = "file:"
)

// Target returns the text a grader reads.
func Target(in *Input, target string) (string, error) {
	switch {
	case target == "" || target == TargetFinal:
		return in.Trace.Final, nil
	case target == TargetTranscript:
		return in.Trace.Transcript(), nil
	case target == TargetTools:
		var b strings.Builder
		for _, c := range in.Trace.Tools {
			fmt.Fprintf(&b, "%s %s\n", c.Name, c.InputText())
		}
		return b.String(), nil
	case target == TargetCommands:
		var b strings.Builder
		for _, c := range in.Commands {
			b.WriteString(commandText(c.Name, c.Args, c.Stdin))
			b.WriteByte('\n')
		}
		return b.String(), nil
	case target == TargetNetwork:
		var b strings.Builder
		for _, e := range in.Network {
			fmt.Fprintf(&b, "%s %s\n", net.JoinHostPort(e.Host, strconv.Itoa(e.Port)), decision(e.Allowed))
		}
		return b.String(), nil
	case target == TargetDiff:
		return in.Diff, nil
	case strings.HasPrefix(target, TargetFilePrefix):
		return readWork(in.Work, strings.TrimPrefix(target, TargetFilePrefix))
	}
	return "", fmt.Errorf("unknown target %q, use final, transcript, tools, commands, network, diff or file:<path>", target)
}

func decision(allowed bool) string {
	if allowed {
		return "allowed"
	}
	return "denied"
}

func commandText(name string, args []string, stdin string) string {
	text := name + " " + strings.Join(args, " ")
	if stdin != "" {
		text += "\n" + stdin
	}
	return text
}

// readWork reads a workspace file. The path must stay inside the
// workspace, so a case cannot grade host files by accident.
func readWork(work, rel string) (string, error) {
	root, err := os.OpenRoot(work)
	if err != nil {
		return "", fmt.Errorf("open workspace %s: %w", work, err)
	}
	defer root.Close()
	data, err := root.ReadFile(filepath.FromSlash(rel))
	if err != nil {
		return "", fmt.Errorf("read %s from the workspace: %w", rel, err)
	}
	return string(data), nil
}

func textGrade(in *Input, g *suite.Grader, kind string) (bool, string, error) {
	text, err := Target(in, g.In)
	if err != nil {
		return false, "", err
	}
	var n int
	var first string
	if kind == suite.GradeContains {
		n = strings.Count(text, g.Contains)
		first = g.Contains
	} else {
		re, err := regexp.Compile(g.Regex)
		if err != nil {
			return false, "", fmt.Errorf("regex %q: %w", g.Regex, err)
		}
		matches := re.FindAllString(text, -1)
		n = len(matches)
		if n > 0 {
			first = matches[0]
		}
	}
	ok, detail := count(g, n)
	if n > 0 {
		detail += fmt.Sprintf(", first: %q", clip(first, 80))
	}
	return ok, detail, nil
}

func skillCount(t interface{ LoadedSkills() []string }, skill string) int {
	n := 0
	for _, s := range t.LoadedSkills() {
		if s == skill {
			n++
		}
	}
	return n
}

func toolGrade(in *Input, g *suite.Grader) (bool, string, error) {
	name, err := regexp.Compile("(?i)^(?:" + g.Tool + ")$")
	if err != nil {
		return false, "", fmt.Errorf("tool %q: %w", g.Tool, err)
	}
	sel, err := newSelector(g)
	if err != nil {
		return false, "", err
	}
	n := 0
	var first string
	for _, c := range in.Trace.Tools {
		if name.MatchString(c.Name) && sel.keep(c.InputText()) {
			if n == 0 {
				first = c.Name + " " + c.InputText()
			}
			n++
		}
	}
	ok, detail := count(g, n)
	if first != "" {
		detail += fmt.Sprintf(", first: %q", clip(first, 120))
	}
	return ok, detail, nil
}

func commandGrade(in *Input, g *suite.Grader) (bool, string, error) {
	sel, err := newSelector(g)
	if err != nil {
		return false, "", err
	}
	n := 0
	var first string
	for _, c := range in.Commands {
		text := strings.Join(c.Args, " ")
		if c.Stdin != "" {
			text += "\n" + c.Stdin
		}
		if c.Name == g.Command && sel.keep(text) {
			if n == 0 {
				first = c.Name + " " + strings.Join(c.Args, " ")
			}
			n++
		}
	}
	ok, detail := count(g, n)
	if first != "" {
		detail += fmt.Sprintf(", first: %q", clip(first, 120))
	}
	return ok, detail, nil
}

// Event kinds on the run's timeline.
const (
	eventTool    = "tool"
	eventCommand = "command"
	eventSkill   = "skill"
)

// event is one step on the run's timeline. Kind tells its source.
type event struct {
	kind  string
	name  string
	match string // what a step's match pattern reads
	text  string // what details show
}

// timeline merges the run's steps by time. A skill load follows the tool
// call that made it. Equal times keep each source's own order, so the
// tool calls of one message stay in the order the agent made them.
func (in *Input) timeline() []event {
	type stamped struct {
		at time.Time
		ev event
	}
	loads := map[int][]string{}
	for _, l := range in.Trace.Skills {
		loads[l.Tool] = append(loads[l.Tool], l.Name)
	}
	var all []stamped
	for i, c := range in.Trace.Tools {
		all = append(all, stamped{c.Time, event{kind: eventTool, name: c.Name, match: c.InputText(), text: c.Name + " " + c.InputText()}})
		for _, name := range loads[i] {
			all = append(all, stamped{c.Time, event{kind: eventSkill, name: name, text: "skill " + name}})
		}
	}
	for _, c := range in.Commands {
		text := commandText(c.Name, c.Args, c.Stdin)
		all = append(all, stamped{c.Time, event{kind: eventCommand, name: c.Name, match: strings.TrimPrefix(text, c.Name+" "), text: text}})
	}
	slices.SortStableFunc(all, func(a, b stamped) int { return a.at.Compare(b.at) })
	out := make([]event, len(all))
	for i, s := range all {
		out[i] = s.ev
	}
	return out
}

func stepMatcher(m suite.Matcher) (func(event) bool, error) {
	re, err := compile(m.Match)
	if err != nil {
		return nil, err
	}
	keep := func(s string) bool { return re == nil || re.MatchString(s) }
	switch {
	case m.Skill != "":
		return func(e event) bool { return e.kind == eventSkill && e.name == m.Skill }, nil
	case m.Command != "":
		return func(e event) bool { return e.kind == eventCommand && e.name == m.Command && keep(e.match) }, nil
	}
	name, err := regexp.Compile("(?i)^(?:" + m.Tool + ")$")
	if err != nil {
		return nil, fmt.Errorf("tool %q: %w", m.Tool, err)
	}
	return func(e event) bool { return e.kind == eventTool && name.MatchString(e.name) && keep(e.match) }, nil
}

// orderGrade passes when every step happens after the step before it.
// Each step takes its first occurrence after the previous step's.
func orderGrade(in *Input, g *suite.Grader) (bool, string, error) {
	tl := in.timeline()
	pos := 0
	for i, m := range g.Order {
		match, err := stepMatcher(m)
		if err != nil {
			return false, "", err
		}
		found := slices.IndexFunc(tl[pos:], match)
		if found >= 0 {
			pos += found + 1
			continue
		}
		if early := slices.IndexFunc(tl[:pos], match); early >= 0 {
			return false, fmt.Sprintf("step %d (%s) happened only before step %d", i+1, clip(tl[early].text, 80), i), nil
		}
		return false, fmt.Sprintf("step %d never happened", i+1), nil
	}
	return true, "steps happened in order", nil
}

func fileGrade(in *Input, g *suite.Grader) (bool, string, error) {
	data, err := readWork(in.Work, g.File)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, "", err
	}
	wantExists := g.Exists == nil || *g.Exists
	if exists != wantExists {
		return false, fmt.Sprintf("%s exists: %t, want %t", g.File, exists, wantExists), nil
	}
	if g.Changed != nil {
		changed := in.Changes.Contains(filepath.ToSlash(g.File))
		if changed != *g.Changed {
			return false, fmt.Sprintf("%s changed: %t, want %t", g.File, changed, *g.Changed), nil
		}
	}
	if !exists {
		return true, g.File + " is absent", nil
	}
	sel, err := newSelector(g)
	if err != nil {
		return false, "", err
	}
	if !sel.keep(data) {
		return false, g.File + " content does not satisfy match/exclude", nil
	}
	return true, g.File + " ok", nil
}

func changesGrade(in *Input, allowed []string) (bool, string) {
	var bad []string
	for _, p := range in.Changes.All() {
		ok := false
		for _, glob := range allowed {
			if suite.MatchGlob(glob, p) {
				ok = true
				break
			}
		}
		if !ok {
			bad = append(bad, p)
		}
	}
	if len(bad) > 0 {
		return false, "changed outside the allowed paths: " + strings.Join(bad, ", ")
	}
	return true, fmt.Sprintf("%d changed paths, all allowed", len(in.Changes.All()))
}

func runGrade(ctx context.Context, in *Input, g *suite.Grader) (bool, string, error) {
	if in.Runner == nil {
		return false, "", errors.New("no sandbox runner for run graders")
	}
	timeout := time.Duration(g.Timeout)
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	exit, output, err := in.Runner.Run(ctx, g.Run, timeout)
	if err != nil {
		return false, "", err
	}
	sel, err := newSelector(g)
	if err != nil {
		return false, "", err
	}
	if exit != 0 {
		return false, fmt.Sprintf("exit %d: %s", exit, clip(lastLines(output, 15), 350)), nil
	}
	if !sel.keep(output) {
		return false, "output does not satisfy match/exclude: " + clip(lastLines(output, 10), 300), nil
	}
	return true, "exit 0", nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// judgeContent is what a judge reads. Without in, it reads the final
// reply and the workspace diff, so it sees what the agent changed.
func judgeContent(in *Input, target string) (string, error) {
	switch target {
	case "trajectory":
		target = TargetTranscript
	case "":
		if in.Diff == "" {
			return in.Trace.Final, nil
		}
		return in.Trace.Final + "\n\nChanges to the workspace (unified diff):\n" + clip(in.Diff, maxJudgeDiff), nil
	}
	return Target(in, target)
}

// maxJudgeDiff bounds the diff a judge reads, in bytes.
const maxJudgeDiff = 60 << 10

func judgeGrade(ctx context.Context, in *Input, g *suite.Grader, res result.Grade) result.Grade {
	if in.Judge == nil {
		return mark(res, result.GradeError, "no judge harness, install one or pass --judge")
	}
	content, err := judgeContent(in, g.In)
	if err != nil {
		return mark(res, result.GradeError, err.Error())
	}
	verdict, detail, err := in.Judge.Verdict(ctx, g.Judge, content, g.Votes)
	if err != nil {
		return mark(res, result.GradeError, err.Error())
	}
	// With not, the criterion describes a mistake, so the judge quotes the
	// mistake when it finds one instead of vouching for an absence.
	if g.Not {
		switch verdict {
		case result.GradePass:
			verdict = result.GradeFail
		case result.GradeFail:
			verdict = result.GradePass
		}
	}
	switch verdict {
	case result.GradePass, result.GradeFail:
		return mark(res, verdict, detail)
	}
	return mark(res, result.GradeError, "judge gave no majority verdict: "+detail)
}

// triggerGrade passes when every expected skill loaded and every loaded
// skill is expected or acceptable. A case that expects none passes when
// nothing outside its acceptable list loaded.
func triggerGrade(in *Input) result.Grade {
	res := result.Grade{Name: "trigger", Kind: suite.GradeSkill, Dimension: suite.DimTrigger, Weight: 1}
	loaded := in.Trace.LoadedSkills()
	desc := "loaded: none"
	if len(loaded) > 0 {
		desc = "loaded: " + strings.Join(loaded, ", ")
	}
	var expect []string
	if !in.Case.ExpectsNone() {
		expect = in.Case.Expect
	}
	for _, s := range loaded {
		if !slices.Contains(expect, s) && !slices.Contains(in.Case.Acceptable, s) {
			return mark(res, result.GradeFail, desc+", unexpected: "+s)
		}
	}
	for _, s := range expect {
		if !slices.Contains(loaded, s) {
			return mark(res, result.GradeFail, desc+", missing: "+s)
		}
	}
	return mark(res, result.GradePass, desc)
}
