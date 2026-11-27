package suite

import (
	"fmt"
	"strings"
)

// Grader kinds, as returned by Grader.Kind.
const (
	GradeRegex    = "regex"
	GradeContains = "contains"
	GradeSkill    = "skill"
	GradeTool     = "tool"
	GradeCommand  = "command"
	GradeOrder    = "order"
	GradeFile     = "file"
	GradeChanges  = "changes"
	GradeRun      = "run"
	GradeJudge    = "judge"
)

// Kind reports which check the grader runs. It fails when the grader sets
// no kind field or more than one.
func (g *Grader) Kind() (string, error) {
	set := g.kinds()
	switch len(set) {
	case 1:
		return set[0], nil
	case 0:
		return "", fmt.Errorf("grader %q sets no check, use one of regex, contains, skill, tool, command, order, file, changes, run or judge", g.Name)
	default:
		return "", fmt.Errorf("grader %q sets several checks (%s), split it into one grader per check", g.Name, strings.Join(set, ", "))
	}
}

func (g *Grader) kinds() []string {
	var set []string
	add := func(on bool, kind string) {
		if on {
			set = append(set, kind)
		}
	}
	add(g.Regex != "", GradeRegex)
	add(g.Contains != "", GradeContains)
	add(g.Skill != "", GradeSkill)
	add(g.Tool != "", GradeTool)
	add(g.Command != "", GradeCommand)
	add(len(g.Order) > 0, GradeOrder)
	add(g.File != "", GradeFile)
	add(g.Changes != nil, GradeChanges)
	add(g.Run != "", GradeRun)
	add(g.Judge != "", GradeJudge)
	return set
}

func (g *Grader) defaultName() string {
	kind, err := g.Kind()
	if err != nil {
		return "grader"
	}
	var subject string
	switch kind {
	case GradeRegex:
		subject = g.Regex
	case GradeContains:
		subject = g.Contains
	case GradeSkill:
		subject = g.Skill
	case GradeTool:
		subject = g.Tool + " " + g.Match
	case GradeCommand:
		subject = g.Command + " " + g.Match
	case GradeFile:
		subject = g.File
	case GradeRun:
		subject = g.Run
	case GradeJudge:
		subject = g.Judge
	case GradeChanges:
		subject = strings.Join(*g.Changes, ",")
	case GradeOrder:
		subject = fmt.Sprintf("%d steps", len(g.Order))
	}
	name := kind + ": " + strings.TrimSpace(subject)
	if len(name) > 60 {
		name = name[:57] + "..."
	}
	return name
}

// Bounds returns the accepted count range of a counting grader. Without
// min and max a grader needs at least 1 match, and with not set it needs 0.
func (g *Grader) Bounds() (minCount, maxCount int) {
	minCount, maxCount = 1, -1
	if g.Not {
		minCount, maxCount = 0, 0
	}
	if g.Min != nil {
		minCount = *g.Min
	}
	if g.Max != nil {
		maxCount = *g.Max
		if g.Min == nil {
			minCount = 0
		}
	}
	return minCount, maxCount
}

// Negative reports whether the grader passes when nothing happens, for
// example a count with a maximum of 0. A case built only from such graders
// passes when the agent does nothing.
func (g *Grader) Negative() bool {
	kind, err := g.Kind()
	if err != nil {
		return false
	}
	switch kind {
	case GradeChanges:
		return true
	case GradeFile:
		return g.Exists != nil && !*g.Exists
	case GradeOrder, GradeRun:
		return false
	case GradeJudge:
		return g.Not
	}
	minCount, _ := g.Bounds()
	return minCount == 0
}

// AppliesTo reports whether the grader is scored in the named arm.
func (g *Grader) AppliesTo(arm string) bool {
	if len(g.Arms) == 0 {
		return true
	}
	for _, a := range g.Arms {
		if a == arm || strings.HasPrefix(arm, a+":") {
			return true
		}
	}
	return false
}
