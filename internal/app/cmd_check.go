package app

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/myoo-ai/eval/internal/cli"
	"github.com/myoo-ai/eval/internal/report"
	"github.com/myoo-ai/eval/internal/run"
	"github.com/myoo-ai/eval/internal/skillset"
	"github.com/myoo-ai/eval/internal/suite"
)

func checkCommand() *cli.Command {
	return &cli.Command{
		Name:    "check",
		Summary: "validate the suite and its skills without running an agent",
		Usage:   "check [suite-dir] [flags]",
		Help: `Reports broken cases, graders that pass when the agent does nothing, skills
without enough cases for a verdict, skill frontmatter problems and skills
whose descriptions overlap (candidates for near-miss trigger cases). It
also prints how many runs the suite plans. Exit code 1 means errors.`,
		MaxArgs: 1,
		Flags: []cli.Flag{
			{Long: "strict", Kind: cli.Bool, Usage: "exit 1 on warnings too"},
		},
		Run: runCheck,
	}
}

func runCheck(env *cli.Env, inv *cli.Invocation) error {
	s, err := loadSuite(env, inv.Args)
	if err != nil {
		return err
	}
	set, err := skillset.Discover(s.Dir, s.Install)
	if err != nil {
		return err
	}
	errs, warns := 0, 0
	for _, f := range set.Lint() {
		fmt.Fprintf(env.Stdout, "%s skill %s: %s\n", f.Severity, f.Skill, f.Msg)
		count(f.Severity, &errs, &warns)
	}
	for _, p := range s.Check(set.Names(), set.ManualOnly()) {
		fmt.Fprintln(env.Stdout, p)
		count(p.Severity, &errs, &warns)
	}
	for _, line := range missingTools(s) {
		fmt.Fprintln(env.Stdout, line)
		warns++
	}
	printNeighbors(env.Stdout, set)
	printPlan(env.Stdout, s, set)
	fmt.Fprintf(env.Stdout, "\n%d errors, %d warnings\n", errs, warns)
	if errs > 0 || inv.Bool("strict") && warns > 0 {
		return &cli.ExitError{Code: 1}
	}
	return nil
}

func count(sev string, errs, warns *int) {
	if sev == suite.SevError {
		*errs++
	} else {
		*warns++
	}
}

func printNeighbors(w io.Writer, set *skillset.Set) {
	pairs := set.Neighbors(0.2)
	if len(pairs) == 0 {
		return
	}
	fmt.Fprintln(w, "\nskills with overlapping descriptions, add trigger cases that ask for one and expect the other not to load:")
	for _, n := range pairs[:min(len(pairs), 10)] {
		fmt.Fprintf(w, "  %s / %s (%.0f%% shared words)\n", n.A, n.B, 100*n.Overlap)
	}
}

// missingTools reports, once per command, the cases whose runs are
// skipped on this machine because a command they require is missing.
func missingTools(s *suite.Suite) []string {
	byTool := map[string][]string{}
	for _, c := range s.Cases {
		for _, name := range run.MissingTools(s, c) {
			byTool[name] = append(byTool[name], c.Name)
		}
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(byTool)) {
		cases := byTool[name]
		out = append(out, fmt.Sprintf("%s %s: not on the sandbox PATH, so %d cases that require it are skipped (%s)", suite.SevWarning, name, len(cases), strings.Join(cases, ", ")))
	}
	return out
}

func printPlan(w io.Writer, s *suite.Suite, set *skillset.Set) {
	var tasks, triggers, runs, tries int
	perSkill := map[string]int{}
	for _, c := range s.Cases {
		arms := len(s.Arms)
		if len(c.Arms) > 0 {
			arms = len(c.Arms)
		}
		if c.Kind == suite.KindTrigger {
			triggers++
			arms = len(slices.DeleteFunc(slices.Clone(s.Arms), func(a string) bool { return a == "none" }))
		} else {
			tasks++
			for _, sk := range c.Skills {
				perSkill[sk]++
			}
		}
		runs += c.Runs * arms
		tries += c.Runs * arms * c.Tries
	}
	fmt.Fprintf(w, "\nplan: %d task cases, %d trigger cases, %d skills, arms %v, %d runs per harness (at most %d agent tries)\n", tasks, triggers, len(set.Skills), s.Arms, runs, tries)
	fmt.Fprintf(w, "verdicts need %d task cases per skill, a margin of %.2f needs more cases the noisier the runs are\n", report.MinCases, s.Margin)
}
